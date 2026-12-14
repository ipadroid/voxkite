package httpapi

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestOperationIDFailureKeepsRegistryIntact(t *testing.T) {
	r := newOperationRegistry(nil, 2, time.Minute)
	r.random = bytes.NewReader(make([]byte, 32))
	op, err := r.create()
	if err != nil {
		t.Fatal(err)
	}
	if !r.transition(op.ID, operationRunning, "") {
		t.Fatal("operation did not start")
	}
	for _, failure := range []string{"duplicate ID", "random read failure"} {
		if got, err := r.create(); got != (operation{}) || !errors.Is(err, speech.ErrInternal) {
			t.Fatalf("%s: got %+v, %v", failure, got, err)
		}
		if got, ok := r.get(op.ID); !ok || got.State != operationRunning {
			t.Fatalf("%s changed the original operation: got %+v", failure, got)
		}
	}
	r.random = bytes.NewReader(bytes.Repeat([]byte{1}, 16))
	if got, err := r.create(); err != nil || got.ID == op.ID || got.State != operationPending {
		t.Fatalf("failed creation consumed a slot: got %+v, %v", got, err)
	}
}

type operationFakeClock struct {
	clock.Clock
	mu  sync.Mutex
	now time.Time
}

func (c *operationFakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *operationFakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestOperationCapacityConcurrent(t *testing.T) {
	c := &operationFakeClock{now: time.Unix(100, 0)}
	r := newOperationRegistry(c, 10, time.Minute)
	var wg sync.WaitGroup
	ids := make(chan string, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			op, err := r.create()
			if err != nil {
				if !errors.Is(err, speech.ErrResourceExhausted) {
					t.Errorf("create: %v", err)
				}
				return
			}
			ids <- op.ID
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		if id == "" || seen[id] {
			t.Errorf("invalid or duplicate ID %q", id)
		}
		seen[id] = true
	}
	if len(seen) != 10 {
		t.Fatalf("got %d entries", len(seen))
	}
	c.advance(time.Hour)
	if _, err := r.create(); !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("active entries expired: %v", err)
	}
}

func TestOperationTransitionsAndTTL(t *testing.T) {
	c := &operationFakeClock{now: time.Unix(100, 0)}
	r := newOperationRegistry(c, 2, time.Minute)
	op, err := r.create()
	if err != nil || op.State != operationPending || op.ID == "" {
		t.Fatalf("create: %+v %v", op, err)
	}
	if r.transition(op.ID, operationCompleted, "") || r.transition("missing", operationRunning, "") || r.transition(op.ID, operationState("unknown"), "") {
		t.Fatal("accepted invalid transition")
	}
	if !r.transition(op.ID, operationRunning, speech.CodeForbidden) {
		t.Fatal("running rejected")
	}
	got, ok := r.get(op.ID)
	if !ok || got.ErrorCode != "" {
		t.Fatalf("running: %+v", got)
	}
	got.State = operationCanceled
	if !r.transition(op.ID, operationFailed, speech.Code("sensitive detail")) {
		t.Fatal("failed rejected")
	}
	got, ok = r.get(op.ID)
	if !ok || got.State != operationFailed || got.ErrorCode != speech.CodeInternal {
		t.Fatalf("failed: %+v", got)
	}
	if r.transition(op.ID, operationCanceled, "") {
		t.Fatal("terminal changed")
	}
	c.advance(time.Minute - time.Nanosecond)
	if _, ok := r.get(op.ID); !ok {
		t.Fatal("expired early")
	}
	c.advance(time.Nanosecond)
	if _, ok := r.get(op.ID); ok || r.transition(op.ID, operationRunning, "") {
		t.Fatal("visible at expiry")
	}
}

func TestOperationTerminalPaths(t *testing.T) {
	for _, tc := range []struct {
		start, end operationState
		code, want speech.Code
	}{
		{operationPending, operationCanceled, speech.CodeForbidden, ""},
		{operationRunning, operationCanceled, speech.CodeForbidden, ""},
		{operationRunning, operationCompleted, speech.CodeForbidden, ""},
		{operationRunning, operationFailed, speech.CodeForbidden, speech.CodeForbidden},
		{operationRunning, operationFailed, "", speech.CodeInternal},
	} {
		t.Run(string(tc.start)+"/"+string(tc.end)+"/"+string(tc.code), func(t *testing.T) {
			r := newOperationRegistry(nil, 0, 0)
			op, err := r.create()
			if err != nil {
				t.Fatal(err)
			}
			if tc.start == operationRunning && !r.transition(op.ID, operationRunning, "") {
				t.Fatal("running")
			}
			if !r.transition(op.ID, tc.end, tc.code) {
				t.Fatal("terminal")
			}
			got, ok := r.get(op.ID)
			if !ok || got.State != tc.end || got.ErrorCode != tc.want {
				t.Fatalf("got %+v", got)
			}
			if r.transition(op.ID, tc.end, tc.code) {
				t.Fatal("terminal transition accepted")
			}
		})
	}
}
