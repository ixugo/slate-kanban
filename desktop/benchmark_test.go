package desktop

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestDesktopBenchmarkOptInAndLocalOrigin(t *testing.T) {
	const origin = "http://127.0.0.1:7090"
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	t.Setenv("SLATE_DESKTOP_BENCH_READY_FILE", "")
	disabled, handler := newDesktopBenchmark(origin, next)
	if disabled.path != "" {
		t.Fatal("benchmark should be disabled by default")
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/benchmark", nil))
	if w.Code != http.StatusAccepted {
		t.Fatalf("disabled probe interrupted application: %d", w.Code)
	}
	file := filepath.Join(t.TempDir(), "ready")
	t.Setenv("SLATE_DESKTOP_BENCH_READY_FILE", file)
	t.Setenv("SLATE_DESKTOP_BENCH_TEXT", "project")
	probe, handler := newDesktopBenchmark(origin, next)
	if probe.path == "" || probe.label != "project" {
		t.Fatal("missing benchmark configuration")
	}
	request := func(method, source, peer string) int {
		r := httptest.NewRequest(method, probe.path, nil)
		r.RemoteAddr = peer
		r.Header.Set("Origin", source)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	for _, invalid := range [][3]string{
		{http.MethodGet, origin, "127.0.0.1:1234"},
		{http.MethodPost, "http://example.com", "127.0.0.1:1234"},
		{http.MethodPost, origin, "192.0.2.1:1234"},
	} {
		if code := request(invalid[0], invalid[1], invalid[2]); code != http.StatusNotFound {
			t.Fatalf("invalid probe: %d", code)
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("invalid request wrote timestamp: %v", err)
	}
	if code := request(http.MethodPost, origin, "127.0.0.1:1234"); code != http.StatusNoContent {
		t.Fatalf("valid probe: %d", code)
	}
	first, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := strconv.ParseInt(string(first), 10, 64); err != nil || n <= 0 {
		t.Fatalf("invalid timestamp: %q", first)
	}
	if code := request(http.MethodPost, origin, "127.0.0.1:4321"); code != http.StatusNoContent {
		t.Fatalf("second probe: %d", code)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != string(first) {
		t.Fatalf("timestamp overwritten: %q, %v", got, err)
	}
}
