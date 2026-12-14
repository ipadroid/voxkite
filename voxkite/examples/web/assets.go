// Package webdemo serves the embedded browser demonstration.
package webdemo

import (
	"bytes"
	"embed"
	"net/http"
	"time"
)

//go:embed index.html demo.css demo.mjs panels.mjs recording.mjs microphone.mjs realtime-connect.mjs realtime-session.mjs pcm-worklet.js resample.mjs
var assets embed.FS

var types = map[string]string{
	"index.html": "text/html; charset=utf-8", "demo.css": "text/css; charset=utf-8", "demo.mjs": "text/javascript; charset=utf-8", "panels.mjs": "text/javascript; charset=utf-8", "recording.mjs": "text/javascript; charset=utf-8", "microphone.mjs": "text/javascript; charset=utf-8", "realtime-connect.mjs": "text/javascript; charset=utf-8", "realtime-session.mjs": "text/javascript; charset=utf-8", "pcm-worklet.js": "text/javascript; charset=utf-8", "resample.mjs": "text/javascript; charset=utf-8",
}

// contentSecurityPolicy confines the demo page to its own origin: no
// inline script or style, no external frames or objects, media only
// from the page origin or a blob URL the page created for TTS playback,
// and connections (fetch and the realtime socket) only to the same
// host. The host comes from the already host-allowlisted request, and
// anything that is not a plain host[:port] falls back to 'self' only.
func contentSecurityPolicy(host string) string {
	connect := "'self'"
	if validDemoHost(host) {
		connect += " ws://" + host + " wss://" + host
	}
	return "default-src 'none'; script-src 'self'; style-src 'self'; " +
		"img-src 'self' blob: data:; media-src 'self' blob:; " +
		"connect-src " + connect + "; worker-src 'self'; " +
		"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
}

func validDemoHost(host string) bool {
	if host == "" || len(host) > 255 {
		return false
	}
	for _, c := range host {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.' || c == '-' || c == ':' || c == '[' || c == ']':
		default:
			return false
		}
	}
	return true
}

// Handler returns a handler for the explicitly listed demo assets.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := ""
		if r.URL.Path == "/demo" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Location", "demo/")
			w.WriteHeader(http.StatusPermanentRedirect)
			return
		}
		if r.URL.Path == "/demo/" {
			name = "index.html"
		} else if len(r.URL.Path) > len("/demo/") && r.URL.Path[:len("/demo/")] == "/demo/" {
			name = r.URL.Path[len("/demo/"):]
		}
		contentType, ok := types[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		data, err := assets.ReadFile(name)
		if err != nil {
			http.Error(w, "asset unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy(r.Host))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
}
