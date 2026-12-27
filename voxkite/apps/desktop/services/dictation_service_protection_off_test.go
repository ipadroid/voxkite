package services

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

func d09ContainsTerm(terms []string, want string) bool {
	for _, term := range terms {
		if term == want {
			return true
		}
	}
	return false
}

// d09RewriteStubHandler 提供本轮定向测试共用的改写响应替身，并正确处理请求解编码错误。
func d09RewriteStubHandler(t *testing.T, onText func(string)) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/text/rewrite" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode rewrite request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if onText != nil {
			onText(req.Text)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"raw_text":        req.Text,
			"normalized_text": "Normalized.",
			"rewritten_text":  "Short.",
			"selected_text":   "Short.",
			"warnings":        []string{},
		}); err != nil {
			t.Errorf("encode rewrite response: %v", err)
		}
	})
}

func TestD09DictationProtectedTermsRespectEffectiveManagedPolicy(t *testing.T) {
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	if _, err := prefSvc.UpsertTerm(preferences.VocabularyTerm{
		Source:  "Voxkite",
		Target:  "Voxkite Pro",
		Enabled: true,
	}); err != nil {
		t.Fatalf("UpsertTerm: %v", err)
	}
	applied, err := prefSvc.ApplyEnabledTerms("Hello Voxkite.", "")
	if err != nil || applied != "Hello Voxkite Pro." {
		t.Fatalf("dictionary replacement must keep working: got (%q,%v)", applied, err)
	}

	rt := NewRuntimeService(RuntimeConfig{})
	setState := func(ownership Ownership, conn ConnState, prot string) {
		rt.mu.Lock()
		rt.snapshot.Ownership = ownership
		rt.snapshot.ConnState = conn
		rt.rewriteProtection = prot
		rt.mu.Unlock()
	}

	cases := []struct {
		name      string
		ownership Ownership
		conn      ConnState
		policy    string
		wantTerms bool
	}{
		{"managed connected off", OwnershipManaged, ConnConnected, preferences.RewriteProtectionOff, false},
		{"managed connected strict", OwnershipManaged, ConnConnected, preferences.RewriteProtectionStrict, true},
		{"managed connected balanced", OwnershipManaged, ConnConnected, preferences.RewriteProtectionBalanced, true},
		{"managed connected unknown empty", OwnershipManaged, ConnConnected, "", true},
		{"managed connected unknown value", OwnershipManaged, ConnConnected, "unexpected", true},
		{"managed disconnected off unknown", OwnershipManaged, ConnDisconnected, preferences.RewriteProtectionOff, true},
		{"external off read-only", OwnershipExternal, ConnConnected, preferences.RewriteProtectionOff, true},
		{"none off", OwnershipNone, ConnConnected, preferences.RewriteProtectionOff, true},
		{"none disconnected off", OwnershipNone, ConnDisconnected, preferences.RewriteProtectionOff, true},
		{"unknown ownership off", Ownership("unexpected"), ConnConnected, preferences.RewriteProtectionOff, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setState(tc.ownership, tc.conn, tc.policy)
			adapter := &preferenceVocabAdapter{svc: prefSvc, runtime: rt}
			terms := adapter.ProtectedTerms()
			if got := d09ContainsTerm(terms, "Voxkite Pro"); got != tc.wantTerms {
				t.Fatalf("ProtectedTerms() = %v, contains target=%v want %v", terms, got, tc.wantTerms)
			}
		})
	}

	t.Run("nil runtime keeps terms", func(t *testing.T) {
		adapter := &preferenceVocabAdapter{svc: prefSvc}
		if terms := adapter.ProtectedTerms(); !d09ContainsTerm(terms, "Voxkite Pro") {
			t.Fatalf("nil runtime ProtectedTerms() = %v, want Voxkite Pro", terms)
		}
	})

	t.Run("concurrent state reads are race free under lock", func(t *testing.T) {
		adapter := &preferenceVocabAdapter{svc: prefSvc, runtime: rt}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := 0; i < 500; i++ {
				if i%2 == 0 {
					setState(OwnershipManaged, ConnConnected, preferences.RewriteProtectionOff)
				} else {
					setState(OwnershipExternal, ConnConnected, preferences.RewriteProtectionStrict)
				}
			}
		}()
		for i := 0; i < 500; i++ {
			_ = adapter.ProtectedTerms()
		}
		<-done
	})
}

func d09WaitTerminal(t *testing.T, svc *DictationService) dictation.SessionSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.GetState()
		switch snap.State {
		case dictation.StateCompleted, dictation.StateFailed, dictation.StateCancelled:
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("dictation session did not terminate; last=%+v", svc.GetState())
	return dictation.SessionSnapshot{}
}

func TestD09RewriteProtectionOffKeepsExplicitProtectedTerms(t *testing.T) {
	rt, _ := newMockRuntimeWithServer(t, d09RewriteStubHandler(t, nil))
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipManaged
	rt.snapshot.ConnState = ConnConnected
	rt.rewriteProtection = preferences.RewriteProtectionOff
	rt.mu.Unlock()
	svc := NewRewriteService(rt)

	// 显式保护词继续作为一致性回退条件，即使受管服务策略为 off。
	withTerms, err := svc.ProcessText(ProcessTextRequest{
		Text:           "Hello Voxkite Pro.",
		Mode:           TextModeRewrite,
		ProtectedTerms: []string{"Voxkite Pro"},
	})
	if err != nil {
		t.Fatalf("ProcessText(with protected terms): %v", err)
	}
	if withTerms.SelectedText != "Hello Voxkite Pro." || withTerms.ActualMode == TextModeRewrite || withTerms.FallbackReason == "" {
		t.Fatalf("explicit protected terms must still force fallback under off: %+v", withTerms)
	}

	// 未显式填写保护词时接受改写结果。
	noTerms, err := svc.ProcessText(ProcessTextRequest{
		Text: "Hello Voxkite Pro.",
		Mode: TextModeRewrite,
	})
	if err != nil {
		t.Fatalf("ProcessText(no protected terms): %v", err)
	}
	if noTerms.SelectedText != "Short." || noTerms.ActualMode != TextModeRewrite || noTerms.FallbackReason != "" {
		t.Fatalf("unexpected result without explicit protected terms: %+v", noTerms)
	}
}

func TestD09DictationSessionProtectedTermsOffKeepsDictionaryReplacement(t *testing.T) {
	cases := []struct {
		name           string
		policy         string
		wantSelected   string
		wantActualMode string
		wantFallback   bool
	}{
		{
			name:           "managed effective off skips dictionary consistency fallback",
			policy:         preferences.RewriteProtectionOff,
			wantSelected:   "Short.",
			wantActualMode: "rewrite",
			wantFallback:   false,
		},
		{
			name:           "managed strict keeps dictionary consistency fallback",
			policy:         preferences.RewriteProtectionStrict,
			wantSelected:   "Hello Voxkite Pro.",
			wantActualMode: "raw",
			wantFallback:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var reqMu sync.Mutex
			var gotRequestText string
			rt, _ := newMockRuntimeWithServer(t, d09RewriteStubHandler(t, func(text string) {
				reqMu.Lock()
				gotRequestText = text
				reqMu.Unlock()
			}))

			mgr, err := preferences.NewManager(t.TempDir())
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			prefSvc := NewPreferenceService(mgr, nil)
			if _, err := prefSvc.UpsertTerm(preferences.VocabularyTerm{
				Source:  "Voxkite",
				Target:  "Voxkite Pro",
				Enabled: true,
			}); err != nil {
				t.Fatalf("UpsertTerm: %v", err)
			}
			p, err := prefSvc.GetPreferences()
			if err != nil {
				t.Fatalf("GetPreferences: %v", err)
			}
			p.TextProcessing.DefaultMode = "rewrite"
			p.TextProcessing.RewriteProtection = tc.policy
			if _, err := prefSvc.SavePreferences(p); err != nil {
				t.Fatalf("SavePreferences: %v", err)
			}
			rt.SetPreferenceService(prefSvc)
			rt.mu.Lock()
			rt.snapshot.Models = []ModelResidencyInfo{{
				ID: "sensevoice-int8", Task: "asr", State: "READY", Verification: "verified", Capabilities: []string{"offline"},
			}}
			rt.snapshot.Capabilities.ASR = CapabilityItem{Task: "asr", Status: CapabilityAvailable, ModelID: "sensevoice-int8"}
			rt.mu.Unlock()

			capProv := &hookedCaptureProvider{
				fakeCaptureProvider: &fakeCaptureProvider{
					devices: []audio.Device{{ID: "default", IsDefault: true}},
					perm:    audio.PermissionStatus{Microphone: "granted"},
				},
				onOpen: func(st *fakeCaptureStream) {
					st.emit(make([]byte, 640))
				},
			}
			speechSvc := NewSpeechService(rt, NewAudioService(capProv))
			speechClient := &fakeSpeechClient{}
			speechSvc.clientFactory = func() (SpeechClient, error) { return speechClient, nil }
			rwSvc := NewRewriteService(rt)
			del := &d06DelivererStub{}
			svc := NewDictationService(speechSvc, rwSvc, prefSvc, platform.Adapter{
				Focus:     &stubServiceFocus{},
				Deliverer: del,
				HUD:       &d06FakeHUD{},
			})
			defer func() {
				if err := svc.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()

			if _, err := svc.StartManual(); err != nil {
				t.Fatalf("StartManual: %v", err)
			}
			deadline := time.Now().Add(3 * time.Second)
			for svc.GetState().State != dictation.StateRecording {
				if time.Now().After(deadline) {
					t.Fatalf("session never entered Recording: %+v", svc.GetState())
				}
				time.Sleep(5 * time.Millisecond)
			}
			if _, err := svc.StopManual(); err != nil {
				t.Fatalf("StopManual: %v", err)
			}
			snap := d09WaitTerminal(t, svc)
			if snap.State != dictation.StateCompleted {
				t.Fatalf("session state = %s, want completed; snap=%+v", snap.State, snap)
			}
			reqMu.Lock()
			reqText := gotRequestText
			reqMu.Unlock()
			if reqText != "Hello Voxkite Pro." {
				t.Fatalf("rewrite request text = %q, want dictionary replacement Hello Voxkite Pro.", reqText)
			}
			if snap.SelectedText != tc.wantSelected {
				t.Fatalf("selected text = %q, want %q (snap=%+v)", snap.SelectedText, tc.wantSelected, snap)
			}
			if snap.ActualMode != tc.wantActualMode {
				t.Fatalf("actualMode = %q, want %q (snap=%+v)", snap.ActualMode, tc.wantActualMode, snap)
			}
			if (snap.FallbackReason != "") != tc.wantFallback {
				t.Fatalf("fallbackReason = %q, wantFallback=%v", snap.FallbackReason, tc.wantFallback)
			}
			del.mu.Lock()
			texts := append([]string(nil), del.texts...)
			del.mu.Unlock()
			if len(texts) != 1 || texts[0] != tc.wantSelected {
				t.Fatalf("delivered texts = %v, want [%q]", texts, tc.wantSelected)
			}
		})
	}
}
