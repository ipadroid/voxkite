package resource

import (
	"errors"
	"math"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func residentCode(t *testing.T, err error, code speech.Code) {
	t.Helper()
	if !errors.Is(err, &speech.Error{Code: code}) {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestResidentValidationAndAccounting(t *testing.T) {
	for _, limit := range []int64{0, -1, math.MinInt64} {
		_, err := NewResidentBudget(limit)
		residentCode(t, err, speech.CodeInvalidArgument)
	}
	b, err := NewResidentBudget(math.MaxInt64)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []ResidentEstimate{{}, {-1, 1, 1}, {1, -1, 1}, {1, 1, -1}, {math.MaxInt64, 1, 0}, {0, math.MaxInt64, 1}} {
		l, err := b.Reserve(e)
		residentCode(t, err, speech.CodeInvalidArgument)
		if l != nil {
			t.Fatal("invalid reservation returned lease")
		}
	}
	if got := b.Snapshot(); got != (ResidentSnapshot{LimitBytes: math.MaxInt64}) {
		t.Fatalf("invalid reservations changed snapshot: %+v", got)
	}
	first := ResidentEstimate{ModelBytes: math.MaxInt64 - 2, WorkspaceBytes: 1, KVBytes: 1}
	l, err := b.Reserve(first)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.Snapshot(); got != (ResidentSnapshot{LimitBytes: math.MaxInt64, Used: first, Active: 1}) {
		t.Fatalf("snapshot = %+v", got)
	}
	_, err = b.Reserve(ResidentEstimate{KVBytes: 1})
	residentCode(t, err, speech.CodeResourceExhausted)
	if got := b.Snapshot(); got.Used != first || got.Active != 1 {
		t.Fatalf("rejection changed accounting: %+v", got)
	}
	l.Release()
	l.Release()
	if got := b.Snapshot(); got != (ResidentSnapshot{LimitBytes: math.MaxInt64}) {
		t.Fatalf("after release: %+v", got)
	}
}

func TestResidentClose(t *testing.T) {
	b, err := NewResidentBudget(10)
	if err != nil {
		t.Fatal(err)
	}
	l, err := b.Reserve(ResidentEstimate{ModelBytes: 2, WorkspaceBytes: 3, KVBytes: 4})
	if err != nil {
		t.Fatal(err)
	}
	residentCode(t, b.Close(), speech.CodeModelNotReady)
	residentCode(t, b.Close(), speech.CodeModelNotReady)
	_, err = b.Reserve(ResidentEstimate{ModelBytes: 1})
	residentCode(t, err, speech.CodeUnavailable)
	if got := b.Snapshot(); !got.Closed || got.Active != 1 {
		t.Fatalf("snapshot = %+v", got)
	}
	l.Release()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestResidentConcurrentContention(t *testing.T) {
	const workers = 100
	b, err := NewResidentBudget(30)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	leases := make(chan *ResidentLease, workers)
	errs := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			l, err := b.Reserve(ResidentEstimate{1, 1, 1})
			if err != nil {
				errs <- err
				return
			}
			leases <- l
		}()
	}
	close(start)
	wg.Wait()
	close(leases)
	close(errs)
	for err := range errs {
		residentCode(t, err, speech.CodeResourceExhausted)
	}
	if got := b.Snapshot(); got != (ResidentSnapshot{LimitBytes: 30, Used: ResidentEstimate{10, 10, 10}, Active: 10}) {
		t.Fatalf("snapshot = %+v", got)
	}
	for l := range leases {
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); l.Release() }()
		}
	}
	wg.Wait()
	if got := b.Snapshot(); got != (ResidentSnapshot{LimitBytes: 30}) {
		t.Fatalf("snapshot after releases = %+v", got)
	}
}

func TestResidentCloseRace(t *testing.T) {
	b, err := NewResidentBudget(1000)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			l, err := b.Reserve(ResidentEstimate{1, 2, 3})
			if err != nil {
				if !errors.Is(err, &speech.Error{Code: speech.CodeUnavailable}) {
					t.Errorf("Reserve: %v", err)
				}
				return
			}
			_ = b.Snapshot()
			l.Release()
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		err := b.Close()
		if err != nil && !errors.Is(err, &speech.Error{Code: speech.CodeModelNotReady}) {
			t.Errorf("Close: %v", err)
		}
	}()
	close(start)
	wg.Wait()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if got := b.Snapshot(); got != (ResidentSnapshot{LimitBytes: 1000, Closed: true}) {
		t.Fatalf("snapshot = %+v", got)
	}
}
