//go:build !(aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris)

package observability

import "testing"

func TestSelfCPUTimeStatsUnsupported(t *testing.T) {
	if _, err := NewSelfCPUTimeStats().SampleCPUTime(); err == nil {
		t.Fatal("expected an error on a platform without a resource usage interface")
	}
}
