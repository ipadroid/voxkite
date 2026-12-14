package webdemo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAssets(t *testing.T) {
	for path, mime := range map[string]string{"/demo/": "text/html", "/demo/index.html": "text/html", "/demo/demo.css": "text/css", "/demo/demo.mjs": "text/javascript", "/demo/panels.mjs": "text/javascript", "/demo/recording.mjs": "text/javascript", "/demo/microphone.mjs": "text/javascript", "/demo/realtime-connect.mjs": "text/javascript", "/demo/realtime-session.mjs": "text/javascript", "/demo/pcm-worklet.js": "text/javascript", "/demo/resample.mjs": "text/javascript"} {
		for _, method := range []string{"GET", "HEAD"} {
			w := httptest.NewRecorder()
			Handler().ServeHTTP(w, httptest.NewRequest(method, path, nil))
			csp := w.Header().Get("Content-Security-Policy")
			if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), mime) || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") || (method == "HEAD" && w.Body.Len() != 0) {
				t.Errorf("%s %s: %d %v CSP=%q", method, path, w.Code, w.Header(), csp)
			}
		}
		w := httptest.NewRecorder()
		Handler().ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("POST %s: %d %v", path, w.Code, w.Header())
		}
	}
	for _, path := range []string{"/demo/missing", "/demo/demo.test.mjs", "/demo/../index.html", "/other"} {
		w := httptest.NewRecorder()
		Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	Handler().ServeHTTP(w, httptest.NewRequest("GET", "/demo", nil))
	if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "demo/" {
		t.Fatalf("redirect: %d %v", w.Code, w.Header())
	}
}

func TestDemoPageHasAllPanelsAndNoInlineScript(t *testing.T) {
	req := httptest.NewRequest("GET", "/demo/", nil)
	w := httptest.NewRecorder()
	Handler().ServeHTTP(w, req)
	body := w.Body.String()
	for _, fragment := range []string{"Voxkite 本地功能测试", "麦克风转写（实时）", "WAV 文件转写", "语音合成（TTS）", "文本改写（Rewrite）", "文本向量（Embedding）", "文本生成（LLM）", `id="token"`, `type="password"`, `id="llmModel"`, `id="refreshModels"`, `<select id="model">`, `<select id="wavModel">`, `<select id="ttsModel">`, `<select id="embeddingModel">`} {
		if !strings.Contains(body, fragment) {
			t.Errorf("/demo/ missing %q", fragment)
		}
	}
	if strings.Contains(body, "<script type=\"module\" src=\"./demo.mjs\"></script>") == false {
		t.Errorf("/demo/ must load the external module script")
	}
	if strings.Contains(body, "onclick=") || strings.Contains(body, "localStorage") || strings.Contains(body, "sessionStorage") {
		t.Errorf("/demo/ must not use inline handlers or web storage")
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "media-src 'self' blob:") || !strings.Contains(csp, "object-src 'none'") {
		t.Errorf("/demo/ CSP missing media/object rules: %q", csp)
	}
}

func TestRealtimeEndpointsUsePageOrigin(t *testing.T) {
	w := httptest.NewRecorder()
	Handler().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18080/demo/realtime-connect.mjs", nil))
	body := w.Body.String()
	for _, fragment := range []string{"new URL(location.origin)", "new URL('/v1/realtime/tickets', origin)", "new URL('/v1/realtime', origin)"} {
		if !strings.Contains(body, fragment) {
			t.Errorf("missing same-origin endpoint expression %q", fragment)
		}
	}
}
