package desktop

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDesktopNetworkAccess(t *testing.T) {
	dir := t.TempDir()
	const origin = "http://127.0.0.1:7090"
	const settings = "/.slate-desktop/test/network"
	handler := func(code int) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
	}
	start := func() http.Handler {
		return newNetworkAccess(dir).wrap(origin, settings, handler(201), handler(200))
	}
	server := start()
	check := func(peer, method, path, source string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, origin+path, nil)
		r.RemoteAddr = peer + ":1234"
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("X-Slate-Desktop", "network")
		r.Header.Set("Origin", source)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s %s: got %d, want %d", peer, method, path, w.Code, want)
		}
	}
	const remote = "192.168.1.2"
	const local = "127.0.0.1"
	check(local, "POST", "/mcp", origin, 201)
	check(remote, "GET", "/", origin, 403)
	check(remote, "GET", "/api/v1/boards", origin, 403)
	check(remote, "POST", settings+"?enabled=true", origin, 403)
	check(local, "POST", settings+"?enabled=true", "https://example.org", 404)
	check(local, "POST", settings+"?enabled=true", origin, 200)
	check(remote, "GET", "/", origin, 200)
	server = start()
	check("203.0.113.1", "GET", "/api/v1/boards", origin, 200)
	for _, path := range []string{"/api/v1/schedule-recipes/1/approve", "/api/v1/schedule-recipes/1/test", "/api/v1/schedules/1/run", "/api/v1/schedule-runs/1/repair"} {
		check(remote, "POST", path, origin, 403)
		check(local, "POST", path, origin, 201)
	}
	check(remote, "PATCH", "/api/v1/schedules/1/enabled", origin, 403)
	check(remote, "GET", "/api/v1/schedules/1/runs", origin, 200)
	check(remote, "POST", "/api/v1/schedule-runs/1/cancel", origin, 200)
	check(remote, "POST", "/api/v1/boards/1/cards", origin, 200)
	check(remote, "POST", "/mcp", origin, 403)
	check(remote, "POST", "/api/v1/update", origin, 403)
	check(remote, "POST", settings+"?enabled=false", origin, 403)
	check(local, "POST", settings+"?enabled=false", origin, 200)
	check(remote, "GET", "/", origin, 403)
	server = start()
	check(remote, "GET", "/", origin, 403)
}
