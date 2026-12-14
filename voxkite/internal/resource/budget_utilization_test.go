package resource

import (
	"sync"
	"testing"
)

func TestGlobalUtilizationAccounting(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 256, MaxSessionBytes: 64, ProviderCopyFactor: 1})
	globalFirst, err := b.Reserve(32, CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.GlobalUtilization(); got != 0.125 {
		t.Fatalf("before sessions = %v, want 0.125", got)
	}
	globalFirst.Release()
	s1, err := b.Session("one")
	if err != nil {
		t.Fatal(err)
	}
	s2, err := b.Session("two")
	if err != nil {
		t.Fatal(err)
	}
	check := func(want float64) {
		t.Helper()
		if got := b.GlobalUtilization(); got != want {
			t.Fatalf("budget utilization = %v, want %v", got, want)
		}
		for _, s := range []*SessionBudget{s1, s2} {
			if got := s.GlobalUtilization(); got != want {
				t.Fatalf("utilization = %v, want %v", got, want)
			}
		}
	}
	check(0)
	ring, err := s1.Reserve(64, CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := s2.Reserve(32, CategoryPending)
	if err != nil {
		t.Fatal(err)
	}
	global, err := b.Reserve(32, CategoryPending)
	if err != nil {
		t.Fatal(err)
	}
	check(0.5)
	flight, err := s1.ReserveInFlight(32)
	if err != nil {
		t.Fatal(err)
	}
	check(0.75)
	if _, err := s1.Reserve(1, CategoryPending); err == nil {
		t.Fatal("session cap reservation succeeded")
	}
	if _, err := b.Reserve(65, CategoryRing); err == nil {
		t.Fatal("global cap reservation succeeded")
	}
	check(0.75)
	full, err := b.Reserve(64, CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	check(1)
	full.Release()
	flight.Release()
	ring.Release()
	if err := s1.Release(); err != nil {
		t.Fatal(err)
	}
	check(0.25)
	pending.Release()
	global.Release()
	check(0)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestGlobalUtilizationNoAllocations(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 256, MaxSessionBytes: 64, ProviderCopyFactor: 1})
	s, err := b.Session("one")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := b.Reserve(64, CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if got := testing.AllocsPerRun(1000, func() {
		if b.GlobalUtilization() != 0.25 || s.GlobalUtilization() != 0.25 {
			t.Fatal("incorrect utilization")
		}
	}); got != 0 {
		t.Fatalf("allocations = %v, want 0", got)
	}
}

func TestGlobalUtilizationConcurrent(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 256, MaxSessionBytes: 128, ProviderCopyFactor: 1})
	s, err := b.Session("one")
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 1000; j++ {
				lease, err := s.Reserve(16, CategoryRing)
				if err != nil {
					t.Errorf("Reserve: %v", err)
					return
				}
				if got := b.GlobalUtilization(); got < 0 || got > 1 {
					t.Errorf("utilization out of bounds: %v", got)
				}
				lease.Release()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 4000; i++ {
			if got := s.GlobalUtilization(); got < 0 || got > 1 {
				t.Errorf("utilization out of bounds: %v", got)
				return
			}
		}
	}()
	close(start)
	wg.Wait()
	if got := s.GlobalUtilization(); got != 0 {
		t.Fatalf("after releases = %v, want 0", got)
	}
}
