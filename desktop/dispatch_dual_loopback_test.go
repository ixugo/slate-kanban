package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Explicit opt-in: an installed real CLI with fresh HOME, no credentials, a
// local synthetic provider and an OS egress fence. No outside model requests.
func TestDualRealNativeLoopback(t *testing.T) {
	if os.Getenv("SLATE_DUAL_REAL_LOOPBACK") != "1" || runtime.GOOS != "darwin" {
		t.Skip("opt-in isolated macOS loopback only")
	}
	codex, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	sandbox, err := exec.LookPath("sandbox-exec")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			w.WriteHeader(400)
			return
		}
		i := calls.Add(1)
		rid := fmt.Sprintf("fixture-response-%d", i)
		mid := fmt.Sprintf("fixture-message-%d", i)
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(name string, v map[string]any) {
			v["type"] = "response." + name
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "data: %s\n\n", b)
			w.(http.Flusher).Flush()
		}
		item := map[string]any{"type": "message", "id": mid, "role": "assistant", "phase": "final_answer", "content": []any{}}
		send("created", map[string]any{"response": map[string]any{"id": rid}})
		send("output_item.added", map[string]any{"item": item, "output_index": 0})
		txt := "Synthetic provider, not approval."
		send("output_text.delta", map[string]any{"item_id": mid, "output_index": 0, "content_index": 0, "delta": txt})
		item["content"] = []any{map[string]any{"type": "output_text", "text": txt}}
		send("output_item.done", map[string]any{"item": item, "output_index": 0})
		send("completed", map[string]any{"response": map[string]any{"id": rid, "usage": map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0}}}})
	}))
	defer server.Close()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	cfg := filepath.Join(root, "codex-home")
	for _, p := range []string{home, cfg} {
		if err = os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	config := fmt.Sprintf(`model_provider = "fixture"
check_for_update_on_startup = false
cli_auth_credentials_store = "file"
[model_providers.fixture]
name = "Local synthetic fixture"
base_url = "%s/v1"
wire_api = "responses"
requires_openai_auth = false
request_max_retries = 0
stream_max_retries = 0
[features]
apps = false
plugins = false
memories = false
[analytics]
enabled = false
`, server.URL)
	if err = os.WriteFile(filepath.Join(cfg, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	port := strings.Split(server.Listener.Addr().String(), ":")
	policy := fmt.Sprintf(`(version 1) (allow default) (deny network-outbound) (allow network-outbound (remote ip "localhost:%s")) (allow network-outbound (remote unix-socket))`, port[len(port)-1])
	sb := filepath.Join(root, "fence.sb")
	if err = os.WriteFile(sb, []byte(policy), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "CODEX_HOME=" + cfg, "PATH=" + os.Getenv("PATH"), "LANG=en_US.UTF-8", "TERM=dumb", "NO_PROXY=127.0.0.1", "HTTP_PROXY=http://127.0.0.1:9", "HTTPS_PROXY=http://127.0.0.1:9", "ALL_PROXY=http://127.0.0.1:9"}
	args := []string{"-f", sb, codex, "app-server", "--listen", "stdio://"}
	profile := dispatchProfile{Host: "codex", Model: "fixture-model", Effort: "medium"}
	role := func(name string, review bool) dispatchSession {
		t.Helper()
		s := dispatchSession{dir: filepath.Join(root, name, "session"), dual: true, reviewReceipt: review}
		if err = os.MkdirAll(s.dir, 0700); err != nil {
			t.Fatal(err)
		}
		return s
	}
	dev, rev := role("developer", false), role("reviewer", true)
	run := func(s dispatchSession, prompt string, readOnly ...bool) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		var stdout, stderr bytes.Buffer
		id, e := runDualCodexTurn(ctx, sandbox, filepath.Dir(s.dir), args, env, profile, prompt, len(readOnly) > 0 && readOnly[0], s, &stdout, &stderr)
		if e != nil {
			t.Fatalf("real app-server: %v\n%s\n%s", e, stdout.String(), stderr.String())
		}
		return id
	}
	devID := run(dev, "initial developer task")
	revID := run(rev, "initial independent review candidate")
	if devID == revID || run(dev, "new review question only", true) != devID || run(rev, "new developer answer only") != revID || calls.Load() != 4 {
		t.Fatalf("identity/request mismatch: %s %s %d", devID, revID, calls.Load())
	}
	t.Logf("four local synthetic requests in two materialized native threads, repeated server restart and same-role continuation")
}
