package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLimitedListenerLifecycle(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := newLimitedListener(raw, 1)
	defer l.Close()
	c1, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	s1, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	c2, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	accepted := make(chan net.Conn, 1)
	errs := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e != nil {
			errs <- e
			return
		}
		accepted <- c
	}()
	select {
	case c := <-accepted:
		c.Close()
		t.Fatal("accepted above limit")
	case <-time.After(50 * time.Millisecond):
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
	_ = s1.Close()
	var s2 net.Conn
	select {
	case s2 = <-accepted:
	case e := <-errs:
		t.Fatal(e)
	case <-time.After(time.Second):
		t.Fatal("slot not released")
	}
	defer s2.Close()
	done := make(chan error, 1)
	go func() { _, e := l.Accept(); done <- e }()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-done:
		if !errors.Is(e, net.ErrClosed) {
			t.Fatalf("close: %v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("close did not unblock accept")
	}
}

func TestLimitedListenerTLSAndUpgrade(t *testing.T) {
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil {
			t.Error("TLS state missing")
		}
		h := w.(http.Hijacker)
		c, rw, err := h.Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = rw.Flush()
		_, _ = io.Copy(io.Discard, c)
	}))
	raw := ts.Listener
	l := newLimitedListener(raw, 1)
	ts.Listener = l
	ts.StartTLS()
	defer ts.Close()
	dial := func() *tls.Conn {
		c, err := tls.Dial("tcp", l.Addr().String(), &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := dial()
	defer c.Close()
	fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil || resp.StatusCode != 101 {
		t.Fatalf("upgrade: %v %v", resp, err)
	}
	raw2, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw2.Close()
	second := tls.Client(raw2, &tls.Config{InsecureSkipVerify: true})
	_ = second.SetDeadline(time.Now().Add(100 * time.Millisecond))
	if err := second.Handshake(); err == nil {
		t.Fatal("TLS handshake exceeded connection limit")
	}
	c.Close()
}

func TestServeHTTPTimeouts(t *testing.T) {
	srv := newServeHTTPServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") }), context.Background())
	if srv.ReadHeaderTimeout != 10*time.Second || srv.IdleTimeout != 60*time.Second || srv.MaxHeaderBytes != 32<<10 || srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Fatalf("unexpected limits: %+v", srv)
	}
	srv.ReadHeaderTimeout = 100 * time.Millisecond
	srv.IdleTimeout = 100 * time.Millisecond
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go srv.Serve(l)
	defer srv.Close()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "GET / HTTP/1.1\r\nHost: localhost\r\nX-Slow: ")
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	b, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 0 && !strings.Contains(string(b), "408") {
		t.Fatalf("slow header response: %q", b)
	}
	c2, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	fmt.Fprint(c2, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n")
	br := bufio.NewReader(c2)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	_ = c2.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("idle connection: %v", err)
	}
}

type failingListener struct{ net.Listener }

func (f failingListener) Accept() (net.Conn, error) { return nil, errors.New("accept failed") }

func TestLimitedListenerAcceptFailureAndClose(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := newLimitedListener(failingListener{raw}, 1)
	for i := 0; i < 2; i++ {
		done := make(chan error, 1)
		go func() { _, e := l.Accept(); done <- e }()
		select {
		case e := <-done:
			if e == nil || e.Error() != "accept failed" {
				t.Fatalf("accept: %v", e)
			}
		case <-time.After(time.Second):
			t.Fatal("failed accept leaked slot")
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	raw2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l2 := newLimitedListener(raw2, 1)
	done := make(chan error, 1)
	go func() { _, e := l2.Accept(); done <- e }()
	if err := l2.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-done:
		if !errors.Is(e, net.ErrClosed) {
			t.Fatalf("accept after close: %v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("close did not unblock underlying accept")
	}
}
