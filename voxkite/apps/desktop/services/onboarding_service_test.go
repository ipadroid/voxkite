package services

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

type stubPermissionChecker struct{}

func (stubPermissionChecker) CheckMicrophone() preferences.PermissionStatus {
	return preferences.PermissionStatus{Kind: preferences.PermissionMicrophone, State: preferences.StateGranted, Granted: true}
}
func (stubPermissionChecker) CheckAccessibility() preferences.PermissionStatus {
	return preferences.PermissionStatus{Kind: preferences.PermissionAccessibility, State: preferences.StateDenied, CanPrompt: true}
}
func (stubPermissionChecker) CheckInputMonitoring() preferences.PermissionStatus {
	return preferences.PermissionStatus{Kind: preferences.PermissionInputMonitoring, State: preferences.StateNotDetermined, CanPrompt: true}
}
func (stubPermissionChecker) CheckAll() preferences.PermissionSummary {
	return preferences.PermissionSummary{
		Microphone:      stubPermissionChecker{}.CheckMicrophone(),
		Accessibility:   stubPermissionChecker{}.CheckAccessibility(),
		InputMonitoring: stubPermissionChecker{}.CheckInputMonitoring(),
		Platform:        runtime.GOOS + "/" + runtime.GOARCH,
		CheckedAt:       time.Now(),
	}
}
func (stubPermissionChecker) OpenSettings(preferences.PermissionKind) error { return nil }

type stubMicBridge struct{}

func (stubMicBridge) ListInputDevices(context.Context) ([]AudioDeviceInfo, error) {
	return []AudioDeviceInfo{{ID: "default", Name: "MacBook Pro Microphone", IsDefault: true, Channels: 1}}, nil
}
func (stubMicBridge) StartMicTest(context.Context, string) (MicTestSession, error) {
	return MicTestSession{SessionID: "mic-1", DeviceID: "default", Active: true}, nil
}
func (stubMicBridge) StopMicTest(context.Context) error { return nil }

type stubQuickASRBridge struct{}

func (stubQuickASRBridge) StartQuickTest(context.Context, string) (TaskRef, error) {
	return TaskRef{TaskID: "qa-1", SessionID: "qa-1"}, nil
}
func (stubQuickASRBridge) StopQuickTest(context.Context, string) (QuickASRResult, error) {
	return QuickASRResult{SessionID: "qa-1", Text: "你好 Voxkite", DurationMs: 1200, ModelID: "sensevoice-int8"}, nil
}
func (stubQuickASRBridge) CancelQuickTest(context.Context, string) error { return nil }

func TestOnboardingPersistenceSkipResetAndComplete(t *testing.T) {
	dataDir := t.TempDir()
	svc, err := NewOnboardingService(OnboardingConfig{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewOnboardingService failed: %v", err)
	}
	if !svc.ShouldShowWizard() {
		t.Fatalf("expected ShouldShowWizard() == true on clean directory")
	}

	if _, err := svc.SetStep(2); err != nil {
		t.Fatalf("SetStep failed: %v", err)
	}
	if _, err := svc.Skip(); err != nil {
		t.Fatalf("Skip failed: %v", err)
	}
	if svc.ShouldShowWizard() {
		t.Fatalf("expected ShouldShowWizard() == false after Skip()")
	}

	// 验证磁盘文件权限为 0600 且重新初始化后状态持久化保留。
	stateFile := filepath.Join(dataDir, "onboarding.json")
	info, err := os.Stat(stateFile)
	if err != nil {
		t.Fatalf("stat onboarding.json: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("onboarding.json perm = %o, want 0600", info.Mode().Perm())
	}

	reloaded, err := NewOnboardingService(OnboardingConfig{DataDir: dataDir})
	if err != nil {
		t.Fatalf("reload OnboardingService failed: %v", err)
	}
	if reloaded.ShouldShowWizard() {
		t.Fatalf("expected skipped state to persist across restart")
	}
	if st := reloaded.GetState(); st.Status != OnboardingStatusSkipped || st.CurrentStep != 2 {
		t.Fatalf("unexpected reloaded state: %+v", st)
	}

	// Reset 后重新进入向导，再 Complete 完成。
	if _, err := reloaded.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if !reloaded.ShouldShowWizard() {
		t.Fatalf("expected ShouldShowWizard() == true after Reset()")
	}
	if _, err := reloaded.Complete(); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if reloaded.ShouldShowWizard() {
		t.Fatalf("expected ShouldShowWizard() == false after Complete()")
	}
}

func TestOnboardingDetectEnvironmentAndBridges(t *testing.T) {
	dataDir := t.TempDir()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": "silero-vad", "version": "v4", "provider": "sherpa-onnx", "task": "vad", "verification": "verified", "capabilities": []string{"vad:speech_detection"}},
					{"id": "sensevoice-int8", "version": "2024-07-17", "provider": "sherpa-onnx", "task": "asr", "verification": "verified", "capabilities": []string{"offline"}},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/models/") && strings.HasSuffix(r.URL.Path, "/status"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/status")
			state := "not_installed"
			if id == "silero-vad" {
				state = "ready"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "state": state, "ref_count": 0})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("new runtime client: %v", err)
	}
	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
	})
	prefSvc := NewPreferenceService(nil, stubPermissionChecker{})

	svc, err := NewOnboardingService(OnboardingConfig{
		DataDir:     dataDir,
		Installer:   installer,
		Preferences: prefSvc,
	})
	if err != nil {
		t.Fatalf("NewOnboardingService failed: %v", err)
	}

	report, err := svc.DetectEnvironment()
	if err != nil {
		t.Fatalf("DetectEnvironment failed: %v", err)
	}
	if report.OS != runtime.GOOS || report.Arch != runtime.GOARCH || report.CPUCores <= 0 {
		t.Fatalf("unexpected hardware info: %+v", report)
	}
	if report.AvailableDiskBytes == nil || *report.AvailableDiskBytes <= 0 {
		t.Fatalf("expected positive real available disk bytes, got %v", report.AvailableDiskBytes)
	}
	if !report.Permissions.Microphone.Granted {
		t.Fatalf("expected granted microphone permission from PreferenceService")
	}
	if len(report.VerifiedInstalledModels) != 1 || report.VerifiedInstalledModels[0] != "silero-vad" {
		t.Fatalf("expected [silero-vad] installed, got %v", report.VerifiedInstalledModels)
	}
	if len(report.RecommendedModels) != 2 {
		t.Fatalf("expected 2 recommended models, got %d", len(report.RecommendedModels))
	}

	// 未注入 D03 桥接时必须返回 CAPABILITY_NOT_READY，不得返回假数据。
	if _, err := svc.StartMicTest("default"); err == nil {
		t.Fatalf("expected CAPABILITY_NOT_READY when MicTestBridge is nil")
	} else {
		var se *ServiceError
		if !errors.As(err, &se) || se.Code != "CAPABILITY_NOT_READY" {
			t.Fatalf("expected CAPABILITY_NOT_READY, got %v", err)
		}
	}

	// 注入 D03 桥接后正常闭环。
	svc.SetMicTestBridge(stubMicBridge{})
	svc.SetQuickASRBridge(stubQuickASRBridge{})
	devs, err := svc.ListInputDevices()
	if err != nil || len(devs) != 1 {
		t.Fatalf("ListInputDevices failed: devs=%+v err=%v", devs, err)
	}
	qaRes, err := svc.StopQuickASR("qa-1")
	if err != nil || qaRes.Text == "" {
		t.Fatalf("StopQuickASR failed: res=%+v err=%v", qaRes, err)
	}
}
