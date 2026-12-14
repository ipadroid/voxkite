package model

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestCompositeIdentitySharingAndIsolation(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{}, 2)
	unblock := make(chan struct{})
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(_ context.Context, _ speech.ModelSpec) (io.Closer, error) {
		calls.Add(1)
		started <- struct{}{}
		<-unblock
		return &lifecycleCloser{}, nil
	}})
	spec := speech.ModelSpec{ID: "same", Options: map[string]string{"a": "b", "c": "d"}}
	identity := LoadIdentity{Task: "asr", Provider: "p"}
	leases := make(chan *Lease, 3)
	errs := make(chan error, 3)
	acquire := func(s speech.ModelSpec, i LoadIdentity) {
		l, e := m.AcquireWithIdentity(context.Background(), s, i)
		leases <- l
		errs <- e
	}
	go acquire(spec, identity)
	<-started
	go acquire(speech.ModelSpec{ID: "same", Options: map[string]string{"c": "d", "a": "b"}}, identity)
	go acquire(spec, LoadIdentity{Task: "tts", Provider: "p"})
	<-started
	close(unblock)
	var ls []*Lease
	for range 3 {
		l := <-leases
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
		ls = append(ls, l)
	}
	if calls.Load() != 2 || m.Status("same").RefCount != 3 || len(m.Models()) != 1 {
		t.Fatalf("loads=%d status=%+v models=%+v", calls.Load(), m.Status("same"), m.Models())
	}
	for _, l := range ls {
		l.Release()
	}
}

func TestCompositeIdentityEncodingAndValidation(t *testing.T) {
	var calls atomic.Int32
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(_ context.Context, _ speech.ModelSpec) (io.Closer, error) {
		calls.Add(1)
		return &lifecycleCloser{}, nil
	}})
	id := LoadIdentity{Task: "t", Provider: "p"}
	specs := []speech.ModelSpec{{ID: "i", Options: map[string]string{"a": "b\x00c"}}, {ID: "i", Options: map[string]string{"a\x00b": "c"}}, {ID: "i", Version: "v"}, {ID: "i", Path: "v"}}
	for _, s := range specs {
		l, e := m.AcquireWithIdentity(context.Background(), s, id)
		if e != nil {
			t.Fatal(e)
		}
		l.Release()
	}
	if calls.Load() != int32(len(specs)) {
		t.Fatalf("loads=%d", calls.Load())
	}
	for _, bad := range []LoadIdentity{{Provider: "p"}, {Task: "t"}, {Task: "t", Provider: "p", ArtifactSHA256: "ABC"}} {
		if l, e := m.AcquireWithIdentity(context.Background(), specs[0], bad); speech.CodeOf(e) != speech.CodeInvalidArgument || l != nil {
			t.Fatalf("invalid identity: %v", e)
		}
	}
}

func TestCompositeUnloadAtomicAndIdle(t *testing.T) {
	clk := mock.NewFakeClock(time.Unix(1700000000, 0))
	var closers []*lifecycleCloser
	m := lifecycleNewManager(t, ManagerOptions{Clock: clk, IdleTimeout: time.Second, Loader: func(_ context.Context, _ speech.ModelSpec) (io.Closer, error) {
		c := &lifecycleCloser{}
		closers = append(closers, c)
		return c, nil
	}})
	spec := speech.ModelSpec{ID: "i"}
	a := LoadIdentity{Task: "a", Provider: "p"}
	b := LoadIdentity{Task: "b", Provider: "p"}
	x, e := m.AcquireWithIdentity(context.Background(), spec, a)
	if e != nil {
		t.Fatal(e)
	}
	y, e := m.AcquireWithIdentity(context.Background(), spec, b)
	if e != nil {
		t.Fatal(e)
	}
	x.Release()
	if e = m.Unload(context.Background(), "i"); speech.CodeOf(e) != speech.CodeModelNotReady || closers[0].closeCount() != 0 {
		t.Fatalf("partial unload: %v", e)
	}
	clk.Advance(time.Second)
	lifecycleWaitFor(t, time.Second, "idle close", func() bool { return closers[0].closeCount() == 1 })
	if closers[1].closeCount() != 0 || m.Status("i").RefCount != 1 {
		t.Fatal("idle closed referenced variant")
	}
	y.Release()
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	if closers[1].closeCount() != 1 {
		t.Fatal("close missed variant")
	}
}

func TestCompositeStatusAndLoadingBlocksUnload(t *testing.T) {
	started, unblock := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var first *lifecycleCloser
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(_ context.Context, _ speech.ModelSpec) (io.Closer, error) {
		if calls.Add(1) == 1 {
			first = &lifecycleCloser{}
			return first, nil
		}
		close(started)
		<-unblock
		return &lifecycleCloser{}, nil
	}})
	spec := speech.ModelSpec{ID: "i"}
	a := LoadIdentity{Task: "a", Provider: "p"}
	b := LoadIdentity{Task: "b", Provider: "p"}
	l, err := m.AcquireWithIdentity(context.Background(), spec, a)
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
	result := make(chan *Lease, 1)
	errs := make(chan error, 1)
	go func() { l, e := m.AcquireWithIdentity(context.Background(), spec, b); result <- l; errs <- e }()
	<-started
	if s := m.Status("i"); s.State != StateReady || s.RefCount != 0 {
		t.Fatalf("status=%+v", s)
	}
	if err := m.Unload(context.Background(), "i"); speech.CodeOf(err) != speech.CodeModelNotReady || first.closeCount() != 0 {
		t.Fatalf("unload=%v closes=%d", err, first.closeCount())
	}
	close(unblock)
	l = <-result
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	l.Release()
	if err := m.Unload(context.Background(), "i"); err != nil || first.closeCount() != 1 {
		t.Fatalf("unload=%v closes=%d", err, first.closeCount())
	}
}

func TestCompositeKeyFieldsAndCanonicalOptions(t *testing.T) {
	spec := speech.ModelSpec{ID: "id", Version: "v", Path: "path", Options: map[string]string{"a": "1", "b": "2"}}
	id := LoadIdentity{Task: "task", Provider: "provider", ArtifactSHA256: strings.Repeat("a", 64)}
	key := lifecycleIdentityKey(spec, id)
	same := spec
	same.Options = map[string]string{"b": "2", "a": "1"}
	if key != lifecycleIdentityKey(same, id) {
		t.Fatal("option order changed key")
	}
	empty := spec
	empty.Options = nil
	emptyKey := lifecycleIdentityKey(empty, id)
	empty.Options = map[string]string{}
	if emptyKey != lifecycleIdentityKey(empty, id) {
		t.Fatal("nil and empty options differ")
	}
	variants := []string{}
	changed := spec
	changed.ID = "other"
	variants = append(variants, lifecycleIdentityKey(changed, id))
	changed = spec
	changed.Version = "other"
	variants = append(variants, lifecycleIdentityKey(changed, id))
	changed = spec
	changed.Path = "other"
	variants = append(variants, lifecycleIdentityKey(changed, id))
	other := id
	other.Task = "other"
	variants = append(variants, lifecycleIdentityKey(spec, other))
	other = id
	other.Provider = "other"
	variants = append(variants, lifecycleIdentityKey(spec, other))
	other = id
	other.ArtifactSHA256 = strings.Repeat("b", 64)
	variants = append(variants, lifecycleIdentityKey(spec, other))
	for _, v := range variants {
		if v == key {
			t.Fatal("identity field omitted from key")
		}
	}
}
