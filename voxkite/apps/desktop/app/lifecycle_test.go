package app

import (
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/services"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// --- D09 回归（审查 16）：关窗 HideToTrayOnClose、退出 KeepDaemonOnExit 四组合，外部不可杀 ---

func TestWindowCloseAndShutdownDecisions(t *testing.T) {
	cases := []struct {
		name       string
		hideToTray bool
		keepDaemon bool
		quitting   bool
		ownership  services.Ownership
		wantCancel bool
		wantHide   bool
		wantQuit   bool
		wantStop   bool
	}{
		{name: "hide+keep", hideToTray: true, keepDaemon: true, ownership: services.OwnershipManaged, wantCancel: true, wantHide: true, wantStop: false},
		{name: "hide+stop managed", hideToTray: true, keepDaemon: false, ownership: services.OwnershipManaged, wantCancel: true, wantHide: true, wantStop: true},
		{name: "close quits UI+keep daemon", hideToTray: false, keepDaemon: true, ownership: services.OwnershipManaged, wantQuit: true, wantStop: false},
		{name: "close quits UI+stop managed", hideToTray: false, keepDaemon: false, ownership: services.OwnershipManaged, wantQuit: true, wantStop: true},
		{name: "external never stopped on quit", hideToTray: false, keepDaemon: false, ownership: services.OwnershipExternal, wantQuit: true, wantStop: false},
		{name: "external never stopped when hiding then quitting", hideToTray: true, keepDaemon: false, ownership: services.OwnershipExternal, wantCancel: true, wantHide: true, wantStop: false},
		{name: "none ownership never stopped", hideToTray: false, keepDaemon: false, ownership: services.OwnershipNone, wantQuit: true, wantStop: false},
		{name: "already quitting allows close", hideToTray: true, keepDaemon: true, quitting: true, ownership: services.OwnershipManaged, wantStop: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cancel, hide, quit := windowCloseAction(tc.hideToTray, tc.quitting)
			if cancel != tc.wantCancel || hide != tc.wantHide || quit != tc.wantQuit {
				t.Fatalf("windowCloseAction(hide=%v quitting=%v) = (cancel=%v hide=%v quit=%v), want (%v %v %v)",
					tc.hideToTray, tc.quitting, cancel, hide, quit, tc.wantCancel, tc.wantHide, tc.wantQuit)
			}
			if got := shutdownStopManaged(tc.keepDaemon, tc.ownership); got != tc.wantStop {
				t.Fatalf("shutdownStopManaged(keep=%v ownership=%v) = %v, want %v", tc.keepDaemon, tc.ownership, got, tc.wantStop)
			}
		})
	}
}

// TestBatchFileDropEventFiltering D03 回修：仅文件转写区拖放目标的真实路径可投递到批量队列事件。
func TestBatchFileDropEventFiltering(t *testing.T) {
	cases := []struct {
		name    string
		files   []string
		details *application.DropTargetDetails
		want    []string
		wantOK  bool
	}{
		{
			name:    "batch drop target accepts real paths",
			files:   []string{"/tmp/a.mp3", " /tmp/b.wav "},
			details: &application.DropTargetDetails{Attributes: map[string]string{"data-file-drop-target": "batch-asr"}},
			want:    []string{"/tmp/a.mp3", "/tmp/b.wav"},
			wantOK:  true,
		},
		{
			name:    "other page target rejected",
			files:   []string{"/tmp/a.mp3"},
			details: &application.DropTargetDetails{Attributes: map[string]string{"data-file-drop-target": "other"}},
			wantOK:  false,
		},
		{
			name:    "missing details rejected",
			files:   []string{"/tmp/a.mp3"},
			details: nil,
			wantOK:  false,
		},
		{
			name:    "empty paths rejected",
			files:   []string{"", "  "},
			details: &application.DropTargetDetails{Attributes: map[string]string{"data-file-drop-target": "batch-asr"}},
			wantOK:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := batchFileDropEvent(tc.files, tc.details)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got %v)", ok, tc.wantOK, got)
			}
			if ok {
				if len(got) != len(tc.want) {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
				for i := range got {
					if got[i] != tc.want[i] {
						t.Fatalf("got %v, want %v", got, tc.want)
					}
				}
			}
		})
	}
	if batchFilesDroppedEvent != "batch.files-dropped" {
		t.Fatalf("event name = %q, want batch.files-dropped", batchFilesDroppedEvent)
	}
}

// D12 回修 12：托盘非激活朗读入口的默认请求须优先中文音色（镜像前端默认策略），无模型时为空请求明确失败。
func TestTraySelectionTTSRequestPrefersZhVoice(t *testing.T) {
	res := services.TTSVoicesResult{
		Installed: true,
		Models:    []services.TTSModelInfo{{ID: services.KokoroModelID}},
		Voices: []services.TTSVoiceInfo{
			{ID: "af_maple", ModelID: services.KokoroModelID, Language: "en-us"},
			{ID: "zf_001", ModelID: services.KokoroModelID, Language: "zh"},
		},
	}
	req := traySelectionTTSRequest(res)
	if req.Voice != "zf_001" || req.Model != services.KokoroModelID {
		t.Fatalf("expected preferred zh voice zf_001, got %+v", req)
	}

	empty := traySelectionTTSRequest(services.TTSVoicesResult{Installed: false})
	if empty.Voice != "" || empty.Model != "" {
		t.Fatalf("uninstalled must yield empty explicit request, got %+v", empty)
	}

	onlyEn := traySelectionTTSRequest(services.TTSVoicesResult{
		Installed: true,
		Voices:    []services.TTSVoiceInfo{{ID: "af_sol", ModelID: "m1", Language: "en-us"}},
	})
	if onlyEn.Voice != "af_sol" || onlyEn.Model != "m1" {
		t.Fatalf("expected first voice fallback, got %+v", onlyEn)
	}
}

func TestResolveInitialDeviceID(t *testing.T) {
	devices := []audio.Device{
		{ID: "mic-usb", Name: "USB Mic"},
		{ID: "mic-builtin", Name: "Built-in Mic", IsDefault: true},
	}
	cases := []struct {
		name        string
		saved       string
		wantID      string
		wantMissing bool
	}{
		{name: "saved present", saved: "mic-usb", wantID: "mic-usb"},
		{name: "saved missing falls back to default", saved: "mic-gone", wantID: "", wantMissing: true},
		{name: "empty means system default", saved: "", wantID: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, missing := resolveInitialDeviceID(tc.saved, devices)
			if got != tc.wantID || missing != tc.wantMissing {
				t.Fatalf("resolveInitialDeviceID(%q) = (%q, %v), want (%q, %v)", tc.saved, got, missing, tc.wantID, tc.wantMissing)
			}
		})
	}
}
