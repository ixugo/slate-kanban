package desktop

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// An opt-in, local-only probe for comparing the two native window hosts.
// The destination is supplied by the benchmark launcher, never by a request.
// Normal desktop runs do not register a probe or inject any benchmark script.
type desktopBenchmark struct {
	path  string
	label string
}

func newDesktopBenchmark(origin string, next http.Handler) (desktopBenchmark, http.Handler) {
	file := os.Getenv("SLATE_DESKTOP_BENCH_READY_FILE")
	if file == "" {
		return desktopBenchmark{}, next
	}
	b := desktopBenchmark{path: "/.slate-desktop/" + rand.Text() + "/benchmark", label: os.Getenv("SLATE_DESKTOP_BENCH_TEXT")}
	var once sync.Once
	return b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != b.path {
			next.ServeHTTP(w, r)
			return
		}
		if !desktopLocalPeer(r) || r.Method != http.MethodPost || r.Header.Get("Origin") != origin {
			http.NotFound(w, r)
			return
		}
		once.Do(func() { _ = os.WriteFile(file, []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0600) })
		w.WriteHeader(http.StatusNoContent)
	})
}

func (s *service) benchmarkScript() string {
	if s.benchmark.path == "" {
		return ""
	}
	return fmt.Sprintf(`;(() => {
	if (location.origin !== %q) return;
	const check = () => {
		if (document.querySelector('.app-header') && document.querySelector('main') &&
		    (!%q || document.body.innerText.includes(%q))) {
			requestAnimationFrame(() => requestAnimationFrame(() => fetch(%q,{method:'POST'}).catch(console.error)));
		} else setTimeout(check, 25);
	};
	check();
	})();`, s.url, s.benchmark.label, s.benchmark.label, s.benchmark.path)
}
