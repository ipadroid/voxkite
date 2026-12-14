package benchmarks

import (
	"reflect"
	"testing"
	"time"
)

func TestResourceAggregation(t *testing.T) {
	samples := []resourceSample{
		{"sensevoice-int8", 2, "warm", 2 * time.Second, time.Second, 200, true},
		{"parakeet-tdt-0.6b-v3-int8", 1, "cold", 0, 0, -1, false},
		{"sensevoice-int8", 2, "warm", time.Second, 2 * time.Second, 100, true},
		{"sensevoice-int8", 2, "warm", -1, 0, -1, false},
		{"sensevoice-int8", 2, "cold", 0, time.Second, 0, true},
		{"sensevoice-int8", 1, "warm", time.Second, time.Second, 1, true},
	}
	before := append([]resourceSample(nil), samples...)
	got, err := aggregateResources(samples)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(samples, before) {
		t.Fatal("input mutated")
	}
	if len(got) != 4 {
		t.Fatalf("groups: %+v", got)
	}
	if got[0].modelID != "parakeet-tdt-0.6b-v3-int8" || got[0].attempts != 1 || got[0].failures != 1 || got[0].stats != nil {
		t.Fatalf("all failures: %+v", got[0])
	}
	if got[1].threads != 1 || got[2].phase != "cold" || got[3].phase != "warm" {
		t.Fatalf("order: %+v", got)
	}
	g := got[3]
	if g.attempts != 3 || g.failures != 1 || g.stats == nil || g.stats.elapsedNanoseconds.p50 != float64(time.Second) || g.stats.elapsedNanoseconds.p95 != float64(2*time.Second) || g.stats.rtf.p50 != .5 || g.stats.rtf.p95 != 2 || g.stats.rssBytes.p50 != 100 || g.stats.rssBytes.p95 != 200 {
		t.Fatalf("summary: %+v %+v", g, g.stats)
	}
	for i, j := 0, len(samples)-1; i < j; i, j = i+1, j-1 {
		samples[i], samples[j] = samples[j], samples[i]
	}
	reversed, err := aggregateResources(samples)
	if err != nil || !reflect.DeepEqual(got, reversed) {
		t.Fatalf("order dependence: %+v %v", reversed, err)
	}
}

func TestResourceValidation(t *testing.T) {
	valid := resourceSample{"sensevoice-int8", 1, "cold", 0, time.Second, 0, true}
	cases := []resourceSample{valid, valid, valid, valid, valid, valid, valid}
	cases[0].modelID = "unknown"
	cases[1].threads = 0
	cases[2].threads = -1
	cases[3].phase = "Cold"
	cases[4].elapsed = -1
	cases[5].audio = 0
	cases[6].rssBytes = -1
	for _, s := range cases {
		if got, err := aggregateResources([]resourceSample{valid, s}); err == nil || got != nil {
			t.Fatalf("accepted invalid sample %+v: %+v %v", s, got, err)
		}
	}
	if got, err := aggregateResources(nil); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
}
