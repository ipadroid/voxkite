package services

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDesktopModelTransitionExcludesOppositeActionBeforeStatus(t *testing.T) {
	for _, first := range []string{"load", "unload"} {
		t.Run(first, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var checks atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/models" {
					if checks.Add(1) == 1 {
						close(entered)
						<-release
					}
					fmt.Fprint(w, `{"models":[{"id":"qwen","task":"llm","version":"v1"}]}`)
				} else if r.URL.Path == "/v1/models/qwen/status" {
					fmt.Fprint(w, `{"id":"qwen","state":"READY","ref_count":0}`)
				} else {
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			defer close(release)
			client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-test", Admin: "admin-test"})
			if err != nil {
				t.Fatal(err)
			}
			svc := NewModelService(ModelServiceOptions{Installer: NewModelInstaller(ModelInstallerOptions{ClientProvider: func() (*RuntimeClient, error) { return client, nil }})})
			start, other := svc.LoadModel, svc.UnloadModel
			if first == "unload" {
				start, other = other, start
			}
			done := make(chan struct{})
			go func() { defer close(done); _, _ = start("qwen") }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("status request never started")
			}
			_, err = other("qwen")
			var se *ServiceError
			if !errors.As(err, &se) || se.Code != "MODEL_IN_USE" || !se.Retryable || checks.Load() != 1 {
				t.Fatalf("second request reached daemon or reported success: checks=%d err=%v", checks.Load(), err)
			}
			// Another model must pass the desktop gate, not be refused
			// because qwen is busy. Its catalog lookup then fails normally.
			_, otherErr := other("second")
			if !errors.As(otherErr, &se) || se.Code != "NOT_FOUND" || checks.Load() != 2 {
				t.Fatalf("unrelated model blocked: checks=%d err=%v", checks.Load(), otherErr)
			}
			release <- struct{}{}
			<-done
			if _, err := svc.LoadModel("qwen"); err != nil {
				t.Fatalf("gate not released: %v", err)
			}
		})
	}
}
