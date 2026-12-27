package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

func TestD09NormalizeRewriteProtectionOff(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"off", preferences.RewriteProtectionOff},
		{" off ", preferences.RewriteProtectionOff},
		{"balanced", preferences.RewriteProtectionBalanced},
		{"strict", preferences.RewriteProtectionStrict},
		{"", preferences.RewriteProtectionStrict},
		{"unknown", preferences.RewriteProtectionStrict},
	}
	for _, tc := range cases {
		if got := normalizeRewriteProtection(tc.in); got != tc.want {
			t.Fatalf("normalizeRewriteProtection(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestD09WriteManagedServeConfigProtectionOff(t *testing.T) {
	dataDir := t.TempDir()
	path, err := writeManagedServeConfigWithProtection(dataDir, "300s", "300s", "", false, false, "", preferences.RewriteProtectionOff)
	if err != nil {
		t.Fatalf("writeManagedServeConfigWithProtection(off) failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read yaml: %v", err)
	}
	if !containsAll(string(raw), "text:\n  cleanup:", "    protection: \"off\"\n") {
		t.Fatalf("off protection must be written explicitly as quoted string in managed-serve.yaml:\n%s", raw)
	}
}

func TestD09RewriteProtectionOffLifecycleTransactions(t *testing.T) {
	fakeBin := buildFakeDaemonForProtectionTests(t)

	newStack := func(t *testing.T) (*preferences.Manager, *PreferenceService, *RuntimeService) {
		t.Helper()
		tmp := t.TempDir()
		mgr, err := preferences.NewManager(filepath.Join(tmp, "prefs"))
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		prefSvc := NewPreferenceService(mgr, nil)
		port, err := allocateLoopbackPort()
		if err != nil {
			t.Fatalf("allocateLoopbackPort: %v", err)
		}
		rt := NewRuntimeService(RuntimeConfig{
			DataDir:          filepath.Join(tmp, "data"),
			VoxkiteConfigDir: filepath.Join(tmp, "cfg"),
			VoxkiteBinary:    fakeBin,
			ExternalPort:     port,
			StartupTimeout:   10 * time.Second,
		})
		rt.SetPreferenceService(prefSvc)
		prefSvc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
			_, err := rt.ApplyPerformancePreferences(profile, idleEnabled, idleSeconds, keepResident)
			return err
		})
		return mgr, prefSvc, rt
	}

	t.Run("stopped service saves off and applies quoted off on next managed start", func(t *testing.T) {
		_, prefSvc, rt := newStack(t)
		p, err := prefSvc.GetPreferences()
		if err != nil {
			t.Fatalf("GetPreferences: %v", err)
		}
		p.TextProcessing.RewriteProtection = preferences.RewriteProtectionOff
		saved, err := prefSvc.SavePreferences(p)
		if err != nil {
			t.Fatalf("SavePreferences(off) while stopped: %v", err)
		}
		if saved.TextProcessing.RewriteProtection != preferences.RewriteProtectionOff {
			t.Fatalf("saved RewriteProtection = %q, want off", saved.TextProcessing.RewriteProtection)
		}
		if snap := rt.Snapshot(); snap.Ownership != OwnershipNone || snap.PID != 0 {
			t.Fatalf("stopped service must not force start: %+v", snap)
		}
		if policy, ok := rt.managedRewriteProtection(); ok {
			t.Fatalf("stopped service must not report effective protection, got %q ok=%v", policy, ok)
		}

		snap, err := rt.StartManaged(false)
		if err != nil {
			t.Fatalf("StartManaged: %v", err)
		}
		defer func() {
			if _, err := rt.StopManaged(); err != nil {
				t.Errorf("StopManaged: %v", err)
			}
		}()
		if snap.Ownership != OwnershipManaged || snap.PID <= 0 {
			t.Fatalf("unexpected snap after StartManaged: %+v", snap)
		}
		raw, err := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
		if err != nil {
			t.Fatalf("read managed-serve.yaml: %v", err)
		}
		if !containsStr(string(raw), "    protection: \"off\"\n") {
			t.Fatalf("next start did not apply quoted off protection:\n%s", raw)
		}
		st, err := readManagedState(rt.cfg.DataDir)
		if err != nil {
			t.Fatalf("readManagedState: %v", err)
		}
		if st.RewriteProtection != preferences.RewriteProtectionOff {
			t.Fatalf("ManagedRuntimeState.RewriteProtection = %q, want off", st.RewriteProtection)
		}
		p2, ok := rt.managedRewriteProtection()
		if !ok || p2 != preferences.RewriteProtectionOff {
			t.Fatalf("managedRewriteProtection() = (%q,%v), want (off,true)", p2, ok)
		}
	})

	t.Run("managed restart applies off and records effective policy", func(t *testing.T) {
		_, prefSvc, rt := newStack(t)
		snap1, err := rt.StartManaged(false)
		if err != nil {
			t.Fatalf("StartManaged: %v", err)
		}
		defer func() {
			if _, err := rt.StopManaged(); err != nil {
				t.Errorf("StopManaged: %v", err)
			}
		}()
		if p, ok := rt.managedRewriteProtection(); !ok || p != preferences.RewriteProtectionStrict {
			t.Fatalf("initial managedRewriteProtection() = (%q,%v), want (strict,true)", p, ok)
		}

		p, err := prefSvc.GetPreferences()
		if err != nil {
			t.Fatalf("GetPreferences: %v", err)
		}
		p.TextProcessing.RewriteProtection = preferences.RewriteProtectionOff
		if _, err := prefSvc.SavePreferences(p); err != nil {
			t.Fatalf("SavePreferences(off) managed: %v", err)
		}
		snap2 := rt.Snapshot()
		if snap2.PID == snap1.PID || snap2.PID <= 0 {
			t.Fatalf("expected managed restart with new PID, old=%d new=%d", snap1.PID, snap2.PID)
		}
		raw, err := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
		if err != nil {
			t.Fatalf("read managed-serve.yaml: %v", err)
		}
		if !containsStr(string(raw), "    protection: \"off\"\n") {
			t.Fatalf("managed restart did not write quoted off protection:\n%s", raw)
		}
		st, err := readManagedState(rt.cfg.DataDir)
		if err != nil {
			t.Fatalf("readManagedState: %v", err)
		}
		if st.RewriteProtection != preferences.RewriteProtectionOff {
			t.Fatalf("ManagedRuntimeState.RewriteProtection = %q, want off", st.RewriteProtection)
		}
		if eff, ok := rt.managedRewriteProtection(); !ok || eff != preferences.RewriteProtectionOff {
			t.Fatalf("managedRewriteProtection() = (%q,%v), want (off,true)", eff, ok)
		}
	})

	t.Run("old service rejecting off does not report success and rolls back", func(t *testing.T) {
		mgr, prefSvc, rt := newStack(t)
		snap1, err := rt.StartManaged(false)
		if err != nil {
			t.Fatalf("StartManaged: %v", err)
		}
		defer func() {
			if _, err := rt.StopManaged(); err != nil {
				t.Errorf("StopManaged: %v", err)
			}
		}()
		pid1 := snap1.PID

		t.Setenv("FAKE_REJECT_PROTECTION_OFF", "1")
		p, err := prefSvc.GetPreferences()
		if err != nil {
			t.Fatalf("GetPreferences: %v", err)
		}
		p.TextProcessing.RewriteProtection = preferences.RewriteProtectionOff
		if _, err := prefSvc.SavePreferences(p); err == nil {
			t.Fatalf("old service rejecting protection off must not report success")
		} else if code := d07ErrorCode(t, err); code != "UNAVAILABLE" {
			t.Fatalf("rejected off error code = %q, want UNAVAILABLE (err=%v)", code, err)
		}
		if got := mgr.GetPreferences().TextProcessing.RewriteProtection; got != preferences.RewriteProtectionStrict {
			t.Fatalf("preference not rolled back after old service rejection: %q", got)
		}
		rt.mu.RLock()
		gotProt := rt.rewriteProtection
		curPID := rt.snapshot.PID
		ownership := rt.snapshot.Ownership
		rt.mu.RUnlock()
		if gotProt != preferences.RewriteProtectionStrict {
			t.Fatalf("runtime rewriteProtection not rolled back: %q", gotProt)
		}
		if ownership != OwnershipManaged || curPID == pid1 || curPID <= 0 || !isProcessAlive(curPID) {
			t.Fatalf("old service not restored after rejecting off: ownership=%s pid1=%d cur=%d alive=%v", ownership, pid1, curPID, isProcessAlive(curPID))
		}
		if eff, ok := rt.managedRewriteProtection(); !ok || eff != preferences.RewriteProtectionStrict {
			t.Fatalf("managedRewriteProtection() = (%q,%v), want (strict,true)", eff, ok)
		}
		st, err := readManagedState(rt.cfg.DataDir)
		if err != nil {
			t.Fatalf("readManagedState: %v", err)
		}
		if st.RewriteProtection != preferences.RewriteProtectionStrict {
			t.Fatalf("ManagedRuntimeState.RewriteProtection = %q, want strict after rollback", st.RewriteProtection)
		}
		raw, err := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
		if err != nil {
			t.Fatalf("read managed-serve.yaml: %v", err)
		}
		if strings.Contains(string(raw), "protection: \"off\"") {
			t.Fatalf("rolled back managed-serve.yaml still contains off:\n%s", raw)
		}
	})

	t.Run("external service is read-only for off and applies pending on next managed start", func(t *testing.T) {
		fake := &d07FakeServer{leases: 0}
		pid, done, cleanup := d07SpawnFakeChild(t)
		defer cleanup()
		rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipExternal)
		rt.mu.Lock()
		rt.cfg.VoxkiteBinary = fakeBin
		rt.mu.Unlock()
		mgr, err := preferences.NewManager(filepath.Join(t.TempDir(), "prefs"))
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		prefSvc := NewPreferenceService(mgr, nil)
		rt.SetPreferenceService(prefSvc)
		prefSvc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
			_, err := rt.ApplyPerformancePreferences(profile, idleEnabled, idleSeconds, keepResident)
			return err
		})

		p, err := prefSvc.GetPreferences()
		if err != nil {
			t.Fatalf("GetPreferences: %v", err)
		}
		p.TextProcessing.RewriteProtection = preferences.RewriteProtectionOff
		if _, err := prefSvc.SavePreferences(p); err != nil {
			t.Fatalf("SavePreferences(off) external: %v", err)
		}
		if !isProcessAlive(pid) {
			t.Fatalf("external process must not be killed")
		}
		if eff, ok := rt.managedRewriteProtection(); ok {
			t.Fatalf("external service must not report managed effective protection, got %q", eff)
		}
		if rt.pendingPerformance == nil || rt.pendingPerformance.rewriteProtection != preferences.RewriteProtectionOff {
			t.Fatalf("pendingPerformance missing off rewriteProtection: %+v", rt.pendingPerformance)
		}

		rt.mu.Lock()
		rt.snapshot.Ownership = OwnershipNone
		rt.snapshot.PID = 0
		rt.client = nil
		rt.mu.Unlock()
		snap, err := rt.StartManaged(false)
		if err != nil {
			t.Fatalf("StartManaged after external: %v", err)
		}
		defer func() {
			if _, err := rt.StopManaged(); err != nil {
				t.Errorf("StopManaged: %v", err)
			}
		}()
		if snap.Ownership != OwnershipManaged {
			t.Fatalf("expected OwnershipManaged, got %v", snap.Ownership)
		}
		raw, err := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
		if err != nil {
			t.Fatalf("read managed-serve.yaml: %v", err)
		}
		if !containsStr(string(raw), "    protection: \"off\"\n") {
			t.Fatalf("pending off protection not applied on next managed start:\n%s", raw)
		}
	})
}
