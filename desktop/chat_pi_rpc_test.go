package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPiRPCChatArguments(t *testing.T) {
	args := []string{"--print", "--mode", "json", "--tools", "read,grep,find,ls,submit_task_batch", "--no-extensions", "--extension", "/tmp/slate.ts", "--session", "/tmp/existing.jsonl", "--", "@/tmp/message.md", "Respond"}
	got, err := piChatRPCArgs(args)
	want := []string{"--mode", "rpc", "--tools", "read,grep,find,ls,submit_task_batch", "--no-extensions", "--extension", "/tmp/slate.ts", "--session", "/tmp/existing.jsonl"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got=%v err=%v", got, err)
	}
	for version, enabled := range map[string]bool{"1.6.1": true, "1.7.0": true, "2.0.0": true, "1.6.0": false, "0.67.0": false, "unknown": false} {
		if piRPCVersionSupported(version) != enabled {
			t.Fatalf("version %s wrong", version)
		}
	}
}

const piFixtureNative = "pi-fixture-session"
const piFixturePrompt = "Initial note\u2028with exact context"
const piFixtureSteer = "\n\nUser guidance for this turn (takes precedence):\nUse newer guidance"

func TestPiRPCFixtureProcess(t *testing.T) {
	mode := os.Getenv("SLATE_PI_RPC_FIXTURE")
	if mode == "" {
		return
	}
	// This test-only subprocess is the official-protocol peer, not an AI CLI.
	// It exits with no testing-framework stdout, exactly like Pi's JSONL mode.
	enc := json.NewEncoder(os.Stdout)
	scan := bufio.NewScanner(os.Stdin)
	read := func() map[string]any {
		if !scan.Scan() {
			os.Exit(20)
		}
		var row map[string]any
		if json.Unmarshal(scan.Bytes(), &row) != nil {
			os.Exit(21)
		}
		return row
	}
	emit := func(row map[string]any) {
		if enc.Encode(row) != nil {
			os.Exit(22)
		}
	}
	response := func(row map[string]any, disposition string) {
		emit(map[string]any{"type": "response", "id": row["id"], "command": row["type"], "success": true, "data": map[string]any{"disposition": disposition}})
	}
	state := read()
	if state["type"] != "get_state" {
		os.Exit(23)
	}
	emit(map[string]any{"type": "response", "id": state["id"], "command": "get_state", "success": true, "data": map[string]any{"sessionId": piFixtureNative, "model": map[string]any{"headers": map[string]string{"secret": "DO_NOT_CAPTURE"}}}})
	if mode == "mismatch" {
		if scan.Scan() {
			os.Exit(24)
		}
		os.Exit(0)
	}
	prompt := read()
	if prompt["type"] != "prompt" || prompt["message"] != piFixturePrompt {
		os.Exit(25)
	}
	response(prompt, "started")
	emit(map[string]any{"type": "agent_start"})
	if mode == "cancel" {
		for scan.Scan() {
		}
		os.Exit(0)
	}
	if mode == "steer" {
		follow := read()
		if follow["type"] != "prompt" || follow["streamingBehavior"] != "steer" || follow["message"] != piFixtureSteer || follow["id"] == prompt["id"] {
			os.Exit(26)
		}
		response(follow, "queued")
	}
	message := func(text, stop string) map[string]any {
		return map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": text}}, "stopReason": stop, "usage": map[string]int{"totalTokens": 123}}
	}
	// There may be automatic provider retry after agent_end. The client
	// must stay alive for the final answer and agent_settled.
	emit(map[string]any{"type": "message_end", "message": message("intermediate", "stop")})
	emit(map[string]any{"type": "agent_end", "willRetry": true})
	emit(map[string]any{"type": "agent_start"})
	final := message("final answer", "stop")
	if mode == "provider-error" {
		final = message("", "error")
	}
	emit(map[string]any{"type": "message_end", "message": final})
	emit(map[string]any{"type": "agent_end", "messages": []map[string]any{final}})
	emit(map[string]any{"type": "agent_settled", "aborted": false})
	finalState := read()
	if finalState["type"] != "get_state" {
		os.Exit(27)
	}
	native := piFixtureNative
	if mode == "changed-session" {
		native = "different"
	}
	emit(map[string]any{"type": "response", "id": finalState["id"], "command": "get_state", "success": true, "data": map[string]any{"sessionId": native}})
	if scan.Scan() {
		os.Exit(27)
	}
	if mode == "exit-error" {
		os.Exit(28)
	}
	os.Exit(0)
}

func piFixtureCommand(t *testing.T, ctx context.Context, mode string) (*exec.Cmd, *dispatchOutput) {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPiRPCFixtureProcess$")
	configureDispatchProcess(cmd)
	cmd.Env = append(os.Environ(), "SLATE_PI_RPC_FIXTURE="+mode)
	cmd.WaitDelay = time.Second
	out := newDispatchOutput()
	cmd.Stdout = out
	return cmd, out
}

func TestPiRPCChatLifecycle(t *testing.T) {
	for _, mode := range []string{"normal", "steer", "provider-error", "exit-error", "mismatch", "changed-session", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			timeout := 5 * time.Second
			if mode == "cancel" {
				timeout = 250 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			cmd, out := piFixtureCommand(t, ctx, mode)
			guidance := piChatGuidance{}
			count := 0
			if mode == "steer" {
				guidance.take = func() []string {
					if count == 0 {
						count++
						return []string{piFixtureSteer}
					}
					return nil
				}
				guidance.restore = func(_ []string) { t.Error("unexpected steer restoration") }
			}
			expected := piFixtureNative
			if mode == "mismatch" {
				expected = "wrong-session"
			}
			err := runPiChatRPC(ctx, cmd, piFixturePrompt, expected, guidance)
			switch mode {
			case "normal", "steer":
				if err != nil {
					t.Fatal(err)
				}
				_, reply := chatReply("pi", out.Bytes())
				if reply != "final answer" || piChatNativeID(out.first.Bytes()) != piFixtureNative {
					t.Fatalf("reply=%q native=%q", reply, piChatNativeID(out.first.Bytes()))
				}
				if mode == "steer" && count != 1 {
					t.Fatalf("steer count %d", count)
				}
				if strings.Contains(out.String(), "DO_NOT_CAPTURE") {
					t.Fatal("provider model metadata leaked")
				}
				if usage := chatReplyUsage("pi", out.Bytes()); usage == nil || usage.Used != 123 {
					t.Fatalf("usage=%v", usage)
				}
			case "provider-error":
				if err == nil || !strings.Contains(err.Error(), "ended with error") {
					t.Fatalf("expected provider failure: %v", err)
				}
			case "exit-error":
				if err == nil {
					t.Fatal("nonzero process exit was marked success")
				}
			case "mismatch":
				if err == nil || !strings.Contains(err.Error(), "prompt was not sent") {
					t.Fatalf("wrong session accepted: %v", err)
				}
			case "changed-session":
				if err == nil || !strings.Contains(err.Error(), "native session changed") {
					t.Fatalf("wrong final session accepted: %v", err)
				}
			case "cancel":
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("wrong cancellation: %v", err)
				}
			default:
				t.Fatal(fmt.Sprint(mode))
			}
		})
	}
}
