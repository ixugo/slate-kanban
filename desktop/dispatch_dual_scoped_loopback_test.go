package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slate-kanban/internal/web/mcpapi"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// End-to-end the production host, not two independent fixture halves. Real
// CLI calls the assigned local MCP receipt tool from synthetic Responses SSE.
// The provider and MCP endpoint are the only permitted IP destinations.
func TestDualRealScopedReceiptLoopback(t *testing.T) {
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
	for _, submit := range []bool{true, false} {
		t.Run(strconv.FormatBool(submit), func(t *testing.T) {
			var validated atomic.Int32
			tool, err := mcpapi.NewCompatibleResultTool(dualReceiptSchema(true), legacyStructuredReceiptSchema(true), func(ctx context.Context, raw json.RawMessage) error {
				reply, e := parseDispatchReceipt(raw, true, true)
				if e != nil {
					return e
				}
				if reply.Outcome != "ask_peer" || reply.Summary != "Explain the fixture boundary." {
					return errors.New("unexpected fixture receipt")
				}
				validated.Add(1)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			toolURL, stop, err := serveDispatchTools(tool.Handler())
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			var calls atomic.Int64
			var toolSeen atomic.Bool
			var feedbackSeen atomic.Bool
			var peerSeen atomic.Bool
			var peerFeedback atomic.Bool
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
				rid := fmt.Sprintf("local-response-%d", i)
				mid := fmt.Sprintf("local-item-%d", i)
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(name string, v map[string]any) {
					v["type"] = "response." + name
					b, _ := json.Marshal(v)
					fmt.Fprintf(w, "data: %s\n\n", b)
					w.(http.Flusher).Flush()
				}
				send("created", map[string]any{"response": map[string]any{"id": rid}})
				if (i == 1 || i == 3) && submit {
					name, namespace := "", ""
					for _, spec := range mapSlice(body, "tools") {
						if n := stringValue(spec, "name"); strings.HasPrefix(n, "mcp__slate_dual_") && strings.HasSuffix(n, "__submit_result") {
							name = n
						}
						if ns := stringValue(spec, "name"); strings.HasPrefix(ns, "mcp__slate_dual_") {
							for _, f := range mapSlice(spec, "tools") {
								if stringValue(f, "name") == "submit_result" {
									name = "submit_result"
									namespace = ns
								}
							}
						}
					}
					if name == "" {
						t.Errorf("scoped submit_result not exposed by real app-server (tool count %d)", len(mapSlice(body, "tools")))
						return
					}
					args := `{"summary":"Explain the fixture boundary.","result":{"outcome":"ask_peer"}}`
					callID := "local-call-1"
					if i == 3 {
						peerSeen.Store(true)
						args = `{"summary":"Understood; use ordinary review.","result":{"outcome":"continue_review"}}`
						callID = "local-call-2"
						for _, spec := range mapSlice(body, "tools") {
							name := stringValue(spec, "name")
							if name == "shell" || name == "shell_command" || name == "exec_command" || name == "apply_patch" {
								t.Errorf("peer turn exposes ordinary code tool %s", name)
							}
						}
					} else {
						toolSeen.Store(true)
					}
					item := map[string]any{"type": "function_call", "id": mid, "call_id": callID, "name": name, "arguments": "", "status": "in_progress"}
					if namespace != "" {
						item["namespace"] = namespace
					}
					send("output_item.added", map[string]any{"item": item, "output_index": 0})
					send("function_call_arguments.delta", map[string]any{"item_id": mid, "output_index": 0, "delta": args})
					item["arguments"] = args
					item["status"] = "completed"
					send("output_item.done", map[string]any{"item": item, "output_index": 0})
				} else {
					for _, item := range mapSlice(body, "input") {
						if stringValue(item, "type") == "function_call_output" && stringValue(item, "call_id") == "local-call-1" {
							feedbackSeen.Store(true)
						}
						if stringValue(item, "type") == "function_call_output" && stringValue(item, "call_id") == "local-call-2" {
							peerFeedback.Store(true)
						}
					}
					item := map[string]any{"type": "message", "id": mid, "role": "assistant", "phase": "final_answer", "content": []any{}}
					send("output_item.added", map[string]any{"item": item, "output_index": 0})
					txt := "Finished this fixture turn. This text alone is not approval."
					send("output_text.delta", map[string]any{"item_id": mid, "output_index": 0, "content_index": 0, "delta": txt})
					item["content"] = []any{map[string]any{"type": "output_text", "text": txt}}
					send("output_item.done", map[string]any{"item": item, "output_index": 0})
				}
				send("completed", map[string]any{"response": map[string]any{"id": rid, "usage": map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0}}}})
			}))
			defer server.Close()
			root := t.TempDir()
			home := filepath.Join(root, "home")
			cfg := filepath.Join(root, "codex-home")
			work := filepath.Join(root, "workspace")
			sessionDir := filepath.Join(root, "role")
			for _, p := range []string{home, cfg, work, sessionDir} {
				if err := os.MkdirAll(p, 0700); err != nil {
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
[mcp_servers.unrelated_fixture]
url = "http://127.0.0.1:9"
`, server.URL)
			if err := os.WriteFile(filepath.Join(cfg, "config.toml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			port := func(raw string) string {
				u, e := url.Parse(raw)
				if e != nil || u.Hostname() != "127.0.0.1" {
					t.Fatal("not a private loopback address")
				}
				return u.Port()
			}
			policy := fmt.Sprintf(`(version 1) (allow default) (deny network-outbound) (allow network-outbound (remote ip "localhost:%s")) (allow network-outbound (remote ip "localhost:%s")) (allow network-outbound (remote unix-socket))`, port(server.URL), port(toolURL))
			sb := filepath.Join(root, "fence.sb")
			if err := os.WriteFile(sb, []byte(policy), 0600); err != nil {
				t.Fatal(err)
			}
			// Wrapper applies the same OS/network fence and credential-free environment
			// to config probes and actual app-server. No production settings are read.
			wrapper := filepath.Join(root, "codex")
			line := fmt.Sprintf("#!/bin/sh\nexec /usr/bin/env -i HOME=%s CODEX_HOME=%s PATH=%s TERM=dumb LANG=en_US.UTF-8 NO_PROXY=127.0.0.1 HTTP_PROXY=http://127.0.0.1:9 HTTPS_PROXY=http://127.0.0.1:9 ALL_PROXY=http://127.0.0.1:9 %s -f %s %s \"$@\"\n", strconv.Quote(home), strconv.Quote(cfg), strconv.Quote(os.Getenv("PATH")), strconv.Quote(sandbox), strconv.Quote(sb), strconv.Quote(codex))
			if err := os.WriteFile(wrapper, []byte(line), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			t.Setenv("CODEX_HOME", cfg)
			session := dispatchSession{dir: sessionDir, dual: true, reviewReceipt: true, structuredReceipt: true, resultURL: toolURL, resultTool: tool, stopTools: stop}
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			reply, e := localDualCodexHost(ctx, wrapper, work, "Ask one fixture clarification only.", dispatchProfile{Host: "codex", Model: "fixture-model", Effort: "medium"}, true, session, []string{"submit_result"})
			if submit {
				if e != nil || reply.Outcome != "ask_peer" || validated.Load() != 1 || !toolSeen.Load() || !feedbackSeen.Load() || calls.Load() != 2 {
					t.Fatalf("actual scoped host failed: reply=%+v error=%v validated=%d calls=%d tool=%v feedback=%v", reply, e, validated.Load(), calls.Load(), toolSeen.Load(), feedbackSeen.Load())
				}
				// Same materialized review thread, new clarification-only capability
				// and read-only tool set. Do not carry old receipt into the new turn.
				prior, e := session.priorThread()
				if e != nil || prior == "" {
					t.Fatal("no materialized thread", e)
				}
				peerTool, e := mcpapi.NewResultTool(peerLaneReceiptSchema(true), func(_ context.Context, raw json.RawMessage) error {
					r, e := parsePeerLaneReceipt(raw, true)
					if e != nil {
						return e
					}
					if r.Outcome != "continue_review" {
						return errors.New("unexpected clarification receipt")
					}
					return nil
				})
				if e != nil {
					t.Fatal(e)
				}
				peerURL, peerStop, e := serveDispatchTools(peerTool.Handler())
				if e != nil {
					t.Fatal(e)
				}
				defer peerStop()
				// Same isolated config, no inherited unrelated MCP on automatic mode.
				cleanConfig := strings.Split(config, "[mcp_servers.unrelated_fixture]")[0]
				if e = os.WriteFile(filepath.Join(cfg, "config.toml"), []byte(cleanConfig), 0600); e != nil {
					t.Fatal(e)
				}
				policy = fmt.Sprintf(`(version 1) (allow default) (deny network-outbound) (allow network-outbound (remote ip "localhost:%s")) (allow network-outbound (remote ip "localhost:%s")) (allow network-outbound (remote unix-socket))`, port(server.URL), port(peerURL))
				if e = os.WriteFile(sb, []byte(policy), 0600); e != nil {
					t.Fatal(e)
				}
				t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
				session.peerOnly = true
				session.dualAutomatic = true
				session.mustResume = true
				session.expectedNative = prior
				session.resultTool = peerTool
				session.resultURL = peerURL
				session.stopTools = peerStop
				peerReply, e := localDualCodexHost(ctx, wrapper, work, "Developer answer: 42. Acknowledge only, then return to normal review.", dispatchProfile{Host: "codex", Model: "fixture-model", Effort: "medium"}, true, session, []string{"submit_result"})
				after, e2 := session.priorThread()
				if e != nil || e2 != nil || after != prior || peerReply.Outcome != "continue_review" || !peerSeen.Load() || !peerFeedback.Load() || calls.Load() != 4 {
					t.Fatalf("real peer-only resume failed: %+v %v %v id stable=%v calls=%d", peerReply, e, e2, after == prior, calls.Load())
				}
			} else if !errors.Is(e, errHostNativeResultMissing) || validated.Load() != 0 || calls.Load() != 1 {
				t.Fatalf("native commentary falsely treated as receipt: %+v %v %d", reply, e, calls.Load())
			}
		})
	}
}
