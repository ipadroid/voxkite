package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServeFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"serve", "--help"}, 0},
		{[]string{"serve", "--bad"}, 2},
		{[]string{"serve", "--port", "-1"}, 2},
		{[]string{"serve", "--host", "0.0.0.0"}, 2},
		{[]string{"serve", "--tls-cert", "missing"}, 2},
		{[]string{"serve", "--tls-cert", "missing", "--tls-key", "missing"}, 1},
	} {
		var out, errout bytes.Buffer
		if got := run(tc.args, &out, &errout); got != tc.code {
			t.Errorf("%v: %d, want %d (%s)", tc.args, got, tc.code, errout.String())
		}
	}
}

func TestServeLoopbackLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	result := make(chan error, 1)
	opts := serveOptions{runtime: serveRuntimeOptions{Mode: "embedded", Environment: environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}}, host: "127.0.0.1", port: 0, tokenFile: filepath.Join(t.TempDir(), "credentials.json"), listening: func(addr string) { ready <- addr }}
	var runtime *serveRuntime
	opts.constructed = func(r *serveRuntime) { runtime = r }
	go func() { result <- serve(ctx, opts) }()
	var addr string
	select {
	case addr = <-ready:
	case err := <-result:
		t.Fatalf("serve: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	for _, tc := range []struct {
		path, host string
		status     int
	}{{"/healthz", addr, 200}, {"/readyz", addr, 200}, {"/healthz", "evil.example", 421}} {
		req, err := http.NewRequest("GET", "http://"+addr+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.status {
			t.Errorf("%s: %d", tc.path, resp.StatusCode)
		}
	}
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timeout")
	}
	if runtime == nil || runtime.ready() {
		t.Fatal("runtime still ready after shutdown")
	}
	if _, err := client.Get("http://" + addr + "/healthz"); err == nil {
		t.Fatal("listener still open")
	}
}

func TestServeTLSAndFailureCleanup(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certFile, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	result := make(chan error, 1)
	opts := serveOptions{webDemo: true, runtime: serveRuntimeOptions{Mode: "embedded", Environment: environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}}, host: "127.0.0.1", tokenFile: filepath.Join(dir, "credentials"), certFile: certFile, keyFile: keyFile, listening: func(addr string) { ready <- addr }}
	go func() { result <- serve(ctx, opts) }()
	var addr string
	select {
	case addr = <-ready:
	case err := <-result:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("certificate")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}, Timeout: 3 * time.Second}
	resp, err := client.Get("https://" + addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	resp, err = client.Get("https://" + addr + "/demo/")
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("TLS demo: %d", resp.StatusCode)
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	opts.port = port
	opts.runtime.Environment.CatalogPath = filepath.Join(dir, "missing")
	opts.listening = nil
	if err := serve(context.Background(), opts); err == nil {
		t.Fatal("missing catalog accepted")
	}
	listener, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)))
	if err != nil {
		t.Fatalf("listener leaked: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestServeWorkerStartFailureClosesListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	opts := serveOptions{host: "127.0.0.1", port: port, tokenFile: filepath.Join(t.TempDir(), "credentials"), runtime: serveRuntimeOptions{Mode: "worker", WorkerPath: filepath.Join(t.TempDir(), "missing-worker"), Environment: environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir()}}}
	if err := serve(context.Background(), opts); err == nil {
		t.Fatal("missing worker accepted")
	}
	listener, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)))
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWebDemoListenerPolicy(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "example.com", "192.0.2.1"} {
		err := serve(context.Background(), serveOptions{host: host, webDemo: true, certFile: "missing", keyFile: "missing"})
		if err == nil || !strings.Contains(err.Error(), "INVALID_ARGUMENT") {
			t.Errorf("%s: %v", host, err)
		}
	}
}

func TestWebDemoRouting(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		ready := make(chan string, 1)
		result := make(chan error, 1)
		opts := serveOptions{webDemo: enabled, host: "localhost", tokenFile: filepath.Join(t.TempDir(), "credentials"), runtime: serveRuntimeOptions{Mode: "embedded", Environment: environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}}, listening: func(addr string) { ready <- addr }}
		go func() { result <- serve(ctx, opts) }()
		var addr string
		select {
		case addr = <-ready:
		case err := <-result:
			t.Fatal(err)
		case <-time.After(5 * time.Second):
			t.Fatal("timeout")
		}
		for _, tc := range []struct {
			path, host string
			status     int
		}{{"/demo/", addr, map[bool]int{false: 404, true: 200}[enabled]}, {"/demo/", "evil.example", 421}, {"/healthz", addr, 200}, {"/v1/models", addr, 401}} {
			req, err := http.NewRequest("GET", "http://"+addr+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = tc.host
			resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.status {
				t.Errorf("enabled=%v %s: %d want %d", enabled, tc.path, resp.StatusCode, tc.status)
			}
		}
		cancel()
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
}
