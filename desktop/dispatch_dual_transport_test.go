package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"
)

type dualFixtureState struct {
	Thread, Turn, Client, Prompt string
	Count                        int
}

func TestDualAppServerFixture(t *testing.T) {
	path := os.Getenv("SLATE_DUAL_FIXTURE")
	if path == "" {
		t.Skip("private fixture subprocess")
	}
	mode := os.Getenv("SLATE_DUAL_CASE")
	var prior dualFixtureState
	if b, e := os.ReadFile(path); e == nil {
		if e = json.Unmarshal(b, &prior); e != nil {
			t.Fatal(e)
		}
	}
	d, e := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	read := func(method string) map[string]any {
		t.Helper()
		var v map[string]any
		if err := d.Decode(&v); err != nil || v["method"] != method {
			t.Fatalf("expected %s: %+v %v", method, v, err)
		}
		return v
	}
	response := func(req map[string]any, result any) {
		t.Helper()
		if err := e.Encode(map[string]any{"id": req["id"], "result": result}); err != nil {
			t.Fatal(err)
		}
	}
	notify := func(method string, p map[string]any) {
		t.Helper()
		if err := e.Encode(map[string]any{"method": method, "params": p}); err != nil {
			t.Fatal(err)
		}
	}
	response(read("initialize"), map[string]any{})
	read("initialized")
	method := "thread/start"
	if prior.Thread != "" {
		method = "thread/resume"
	}
	r := read(method)
	p := mapValue(r, "params")
	if prior.Thread == "" {
		prior.Thread = uuid.NewV4().String()
	} else if p["threadId"] != prior.Thread || p["excludeTurns"] != true {
		t.Fatal("wrong resumed thread")
	}
	policyType := "workspaceWrite"
	if p["sandbox"] == "read-only" {
		policyType = "readOnly"
	}
	response(r, map[string]any{"thread": map[string]any{"id": prior.Thread}, "cwd": p["cwd"], "model": p["model"], "sandbox": map[string]any{"type": policyType, "networkAccess": false}, "approvalPolicy": "never"})
	item := func() map[string]any {
		return map[string]any{"type": "userMessage", "id": "input-item", "clientId": prior.Client, "content": []any{map[string]any{"type": "text", "text": prior.Prompt}}}
	}
	reconcile := func() {
		r := read("thread/turns/list")
		response(r, map[string]any{"data": []any{map[string]any{"id": prior.Turn, "status": "completed"}}})
		r = read("thread/items/list")
		response(r, map[string]any{"data": []any{map[string]any{"turnId": prior.Turn, "item": item()}}})
	}
	if mode == "recover" {
		reconcile()
		return
	}
	if mode == "hang-read" {
		time.Sleep(60 * time.Second)
		return
	}
	r = read("turn/start")
	p = mapValue(r, "params")
	in := mapSlice(p, "input")
	if len(in) != 1 || p["threadId"] != prior.Thread || p["approvalPolicy"] != "never" {
		t.Fatal("not exact delta")
	}
	prior.Client = stringValue(p, "clientUserMessageId")
	prior.Prompt = stringValue(in[0], "text")
	prior.Turn = uuid.NewV4().String()
	prior.Count++
	raw, _ := json.Marshal(prior)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if mode == "lost-ack" {
		return
	}
	response(r, map[string]any{"turn": map[string]any{"id": prior.Turn}})
	for range 2 {
		notify("item/completed", map[string]any{"threadId": prior.Thread, "turnId": prior.Turn, "item": item()})
		notify("item/completed", map[string]any{"threadId": prior.Thread, "turnId": prior.Turn, "item": map[string]any{"id": "answer", "type": "agentMessage", "text": "fixture response, not approval"}})
	}
	if mode == "orphan" {
		child := exec.Command("sleep", "60")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+".child", []byte(strconv.Itoa(child.Process.Pid)), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(600 * time.Millisecond)
	}
	notify("turn/completed", map[string]any{"threadId": prior.Thread, "turn": map[string]any{"id": "foreign", "status": "completed"}})
	notify("turn/completed", map[string]any{"threadId": prior.Thread, "turn": map[string]any{"id": prior.Turn, "status": "completed"}})
	reconcile()
	if mode == "nonzero-exit" {
		os.Exit(7)
	}
}
func TestDualNativeTransportResumeAndUncertain(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	state := filepath.Join(root, "provider-state.json")
	s := dispatchSession{dir: filepath.Join(root, "developer"), dual: true}
	if e = os.MkdirAll(s.dir, 0700); e != nil {
		t.Fatal(e)
	}
	args := []string{"-test.run=^TestDualAppServerFixture$"}
	profile := dispatchProfile{Host: "codex", Model: "fixture", Effort: "high"}
	run := func(mode, prompt string) (string, error, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		var out, stderr bytes.Buffer
		env := append(os.Environ(), "SLATE_DUAL_FIXTURE="+state, "SLATE_DUAL_CASE="+mode)
		native, err := runDualCodexTurn(ctx, exe, root, args, env, profile, prompt, false, s, &out, &stderr)
		if err != nil {
			t.Log(stderr.String())
		}
		return native, err, out.String()
	}
	first, err, out := run("normal", "first full task")
	if err != nil || first == "" || strings.Count(out, "fixture response, not approval") != 1 {
		t.Fatalf("first %s %v %s", first, err, out)
	}
	second, err, _ := run("normal", "only new question")
	if err != nil || first != second {
		t.Fatalf("thread did not resume %s %v", second, err)
	}
	_, err, _ = run("lost-ack", "delivered maybe")
	if !errors.Is(err, errDualTurnUncertain) {
		t.Fatalf("ack ambiguity %v", err)
	}
	_, err, _ = run("recover", "must not resend")
	if !errors.Is(err, errDualTurnReconciled) {
		t.Fatalf("reconcile %v", err)
	}
	third, err, _ := run("normal", "fresh next instruction")
	if err != nil || third != first {
		t.Fatalf("recovered %s %v", third, err)
	}
	var st dualFixtureState
	b, _ := os.ReadFile(state)
	if e = json.Unmarshal(b, &st); e != nil || st.Count != 4 || st.Prompt != "fresh next instruction" {
		t.Fatalf("unexpected mutation count %s %v", strconv.Quote(string(b)), e)
	}
}

func TestDualNativeLifecycleExitAndBlockedInput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX child fixture")
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	for _, mode := range []string{"nonzero-exit", "hang-read", "orphan"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			state := filepath.Join(root, "fixture.json")
			s := dispatchSession{dir: filepath.Join(root, "role"), dual: true}
			if e := os.MkdirAll(s.dir, 0700); e != nil {
				t.Fatal(e)
			}
			env := append(os.Environ(), "SLATE_DUAL_FIXTURE="+state, "SLATE_DUAL_CASE="+mode)
			profile := dispatchProfile{Host: "codex", Model: "fixture", Effort: "high"}
			timeout := 8 * time.Second
			prompt := "normal fixture"
			if mode == "hang-read" {
				timeout = 500 * time.Millisecond
				prompt = strings.Repeat("blocked-input", 500000)
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			unrelated := exec.Command("sleep", "60")
			if e := unrelated.Start(); e != nil {
				t.Fatal(e)
			}
			defer func() { _ = unrelated.Process.Kill(); _ = unrelated.Wait() }()
			stamp, _ := processStamp(unrelated.Process.Pid)
			var stdout, stderr bytes.Buffer
			started := time.Now()
			id, err := runDualCodexTurn(ctx, exe, root, []string{"-test.run=^TestDualAppServerFixture$"}, env, profile, prompt, false, s, &stdout, &stderr)
			if mode == "orphan" {
				raw, e := os.ReadFile(state + ".child")
				if e != nil {
					t.Fatal(e)
				}
				pid, _ := strconv.Atoi(string(raw))
				if p, e := os.FindProcess(pid); e == nil {
					defer p.Kill()
				}
				if err != nil || id == "" || time.Since(started) > 7*time.Second {
					t.Fatalf("orphan drain failed %v %s %s", err, stdout.String(), stderr.String())
				}
				if _, e := processStamp(pid); e == nil && !dispatchCompletionLeaderGone(pid) {
					t.Fatal("owned child remained")
				}
			} else if err == nil || id != "" || time.Since(started) > 7*time.Second {
				t.Fatalf("abnormal did not fail bounded: %v %s", err, id)
			}
			if now, e := processStamp(unrelated.Process.Pid); e != nil || now != stamp {
				t.Fatal("unrelated process was affected")
			}
		})
	}
}
