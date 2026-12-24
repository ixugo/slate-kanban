package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Pi 1.6.1's documented RPC has agent_settled (unlike older low-level
// agent_end-only streams). Unknown/older installs keep the existing print
// transport; never replay a prompt after an RPC model run has started.
func chatPiRPCSupported(ctx context.Context, exe string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, exe, "--version").Output()
	if err != nil {
		return false
	}
	return piRPCVersionSupported(strings.TrimSpace(string(raw)))
}
func piRPCVersionSupported(v string) bool {
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return false
	}
	var nums [3]int
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return false
		}
		nums[i] = n
	}
	return nums[0] > 1 || nums[0] == 1 && (nums[1] > 6 || nums[1] == 6 && nums[2] >= 1)
}

// Convert the existing chat argument list without changing allowed tools,
// session selection, native model or scoped task extension.
func piChatRPCArgs(printArgs []string) ([]string, error) {
	out := make([]string, 0, len(printArgs))
	mode := false
	for i := 0; i < len(printArgs); i++ {
		switch printArgs[i] {
		case "--print":
			continue
		case "--mode":
			if i+1 >= len(printArgs) || printArgs[i+1] != "json" {
				return nil, errors.New("invalid Pi print mode")
			}
			out = append(out, "--mode", "rpc")
			i++
			mode = true
		case "--":
			if !mode {
				return nil, errors.New("Pi RPC mode missing")
			}
			// RPC explicitly rejects @file CLI arguments: prompt carries the exact
			// same text, including skill and local attachment context, on stdin.
			return out, nil
		default:
			out = append(out, printArgs[i])
		}
	}
	return nil, errors.New("Pi chat prompt arguments missing")
}

type piChatGuidance struct {
	take    func() []string
	restore func([]string)
}

type piChatRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Command string `json:"command"`
	Success bool   `json:"success"`
	Data    struct {
		Disposition string `json:"disposition"`
		SessionID   string `json:"sessionId"`
	} `json:"data"`
	Aborted bool `json:"aborted"`
	Message struct {
		Role       string `json:"role"`
		StopReason string `json:"stopReason"`
	} `json:"message"`
}

type piChatPending struct {
	id        string
	guidance  []string
	startedAt int
}

// runPiChatRPC implements the installed Pi JSONL RPC contract. Completion is
// agent_settled, not command response nor low-level agent_end. Stdout records
// continue through the normal Slate renderer/usage capture unchanged.
func runPiChatRPC(ctx context.Context, cmd *exec.Cmd, prompt, expectedNative string, guidance piChatGuidance) (runErr error) {
	output := cmd.Stdout
	if output == nil {
		output = io.Discard
	}
	cmd.Stdout = nil
	cmd.Stdin = nil
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return err
	}
	readerCtx, cancelReader := context.WithCancel(ctx)
	defer cancelReader()
	records := make(chan []byte, 16)
	readError := make(chan error, 1)
	go func() {
		defer close(records)
		scan := bufio.NewScanner(stdout)
		scan.Buffer(make([]byte, 64<<10), 16<<20)
		// Scanner's ScanLines splits LF only; JSON may contain U+2028/U+2029.
		for scan.Scan() {
			line := append([]byte(nil), scan.Bytes()...)
			select {
			case records <- line:
			case <-readerCtx.Done():
				readError <- readerCtx.Err()
				return
			}
		}
		readError <- scan.Err()
	}()
	// Close stdin to let Pi flush its session. A wedged child is terminated
	// using Slate's existing process-tree cancellation, not left orphaned.
	finished := false
	defer func() {
		_ = stdin.Close()
		if !finished && cmd.Cancel != nil {
			_ = cmd.Cancel()
		}
		cancelReader()
		waitErr := cmd.Wait()
		if runErr == nil && waitErr != nil {
			runErr = waitErr
		}
	}()
	enc := json.NewEncoder(stdin)
	nextID := 1
	var outstanding *piChatPending
	started := 0
	settled := false
	accepted := false
	stopping := false
	terminalStop := ""
	send := func(text string, steer []string) error {
		id := "slate-pi-" + strconv.Itoa(nextID)
		nextID++
		command := map[string]any{"id": id, "type": "prompt", "message": text}
		if len(steer) > 0 {
			command["streamingBehavior"] = "steer"
		}
		if err := enc.Encode(command); err != nil {
			return err
		}
		outstanding = &piChatPending{id: id, guidance: steer, startedAt: started}
		return nil
	}
	const stateID = "slate-pi-state"
	if err := enc.Encode(map[string]string{"id": stateID, "type": "get_state"}); err != nil {
		return err
	}
	stateVerified := false
	var actualSession string
	finalVerified, confirmingFinal := false, false
	const finalStateID = "slate-pi-final-state"
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	var stopTimer *time.Timer
	defer func() {
		if stopTimer != nil {
			stopTimer.Stop()
		}
	}()
	var stopDeadline <-chan time.Time
	restore := func() {
		if outstanding != nil && len(outstanding.guidance) > 0 && guidance.restore != nil {
			guidance.restore(outstanding.guidance)
		}
		outstanding = nil
	}
	defer restore()
	// Ordinary chat can steer the same live RPC. Task-chat steering still
	// restarts the original session to discard an obsolete staged task batch.
	steer := func() error {
		if stopping || confirmingFinal || !accepted || outstanding != nil || guidance.take == nil {
			return nil
		}
		pending := guidance.take()
		if len(pending) == 0 {
			return nil
		}
		finalVerified = false
		if err := send(strings.Join(pending, ""), pending); err != nil {
			if guidance.restore != nil {
				guidance.restore(pending)
			}
			return err
		}
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stopDeadline:
			return errors.New("Pi RPC did not shut down after agent_settled")
		case <-ticker.C:
			if err := steer(); err != nil {
				return err
			}
		case line, ok := <-records:
			if !ok {
				e := <-readError
				if e != nil {
					return e
				}
				if !stopping {
					return errors.New("Pi RPC exited before agent_settled")
				}
				finished = true
				return nil
			}
			var row piChatRecord
			if err := json.Unmarshal(line, &row); err != nil {
				return errors.New("invalid Pi RPC JSONL record")
			}
			if row.Type == "response" && row.ID == stateID && row.Command == "get_state" {
				if stateVerified || !row.Success || row.Data.SessionID == "" {
					return errors.New("Pi RPC did not confirm native session")
				}
				if expectedNative != "" && row.Data.SessionID != expectedNative {
					return errors.New("Pi RPC returned a different native session; prompt was not sent")
				}
				stateVerified = true
				actualSession = row.Data.SessionID
				// State includes the whole provider model declaration. Retain
				// only the native ID needed for recovery; no model config.
				safe, _ := json.Marshal(map[string]any{"type": "response", "id": stateID, "command": "get_state", "data": map[string]string{"sessionId": row.Data.SessionID}})
				if _, err := output.Write(append(safe, '\n')); err != nil {
					return err
				}
				if err := send(prompt, nil); err != nil {
					return err
				}
				continue
			}
			if row.Type == "response" && row.ID == finalStateID && row.Command == "get_state" {
				if !confirmingFinal || !row.Success || row.Data.SessionID != actualSession {
					return errors.New("Pi RPC native session changed during conversation")
				}
				finalVerified = true
				confirmingFinal = false
			} else if _, err := output.Write(append(line, '\n')); err != nil {
				return err
			}

			switch row.Type {
			case "agent_start":
				started++
				settled = false
				terminalStop = ""
			case "message_end":
				if row.Message.Role == "assistant" {
					terminalStop = row.Message.StopReason
				}
			case "response":
				if row.ID == finalStateID && row.Command == "get_state" {
					break
				}
				if outstanding == nil || row.ID != outstanding.id || row.Command != "prompt" {
					continue
				}
				if !row.Success {
					restore()
					return errors.New("Pi RPC rejected prompt")
				}
				// A started follow-up may race the previous settled record. Wait
				// for its own run unless its start (and possibly settle) already
				// arrived since the command was sent.
				switch row.Data.Disposition {
				case "started":
					if started == outstanding.startedAt {
						settled = false
					}
				case "queued":
				case "handled":
					if !accepted || settled {
						settled = true
					}
				default:
					return errors.New("unknown Pi prompt disposition")
				}
				accepted = true
				outstanding = nil
			case "agent_settled":
				if row.Aborted {
					return errors.New("Pi RPC run aborted")
				}
				settled = true
			case "extension_ui_request":
				// The only allowed extension is the scoped Slate task tool; never
				// fabricate an approval or answer a host-side prompt.
				return errors.New("Pi RPC requested unsupported user interaction")
			}
			if settled && accepted && outstanding == nil && !stopping {
				// Last-chance user guidance before ending this native process.
				if err := steer(); err != nil {
					return err
				}
				if outstanding != nil {
					continue
				}
				if terminalStop == "error" || terminalStop == "aborted" {
					return fmt.Errorf("Pi RPC ended with %s", terminalStop)
				}
				if !finalVerified {
					if !confirmingFinal {
						if err := enc.Encode(map[string]string{"id": finalStateID, "type": "get_state"}); err != nil {
							return err
						}
						confirmingFinal = true
					}
					continue
				}
				stopping = true
				if err := stdin.Close(); err != nil {
					return err
				}
				stopTimer = time.NewTimer(5 * time.Second)
				stopDeadline = stopTimer.C
			}
		}
	}
}

// Prefer the native get_state response over a guessed history file when a
// verified Pi RPC session is running. First capture survives bounded tail.
func piChatNativeID(raw []byte) string {
	for _, line := range strings.Split(string(raw), "\n") {
		var row piChatRecord
		if json.Unmarshal([]byte(line), &row) == nil && row.Type == "response" && row.ID == "slate-pi-state" && row.Command == "get_state" {
			return row.Data.SessionID
		}
	}
	return ""
}
