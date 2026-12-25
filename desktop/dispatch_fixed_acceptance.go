package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

// Host-owned fixed Go checks. No public configuration or model-provided
// executable/arguments exist in this experimental candidate.
type fixedGoAssertion struct {
	Criterion kanban.AcceptanceCriterion
	Tests     []string // exact package/TestName identities, configured beforehand
}
type fixedGoCheck struct {
	GoPath     string
	Race       bool
	Assertions []fixedGoAssertion
}
type fixedGoResult struct {
	RunID    string            `json:"run_id"`
	Race     bool              `json:"race"`
	ExitCode *int              `json:"exit_code,omitempty"`
	State    string            `json:"state"`
	Results  map[string]string `json:"assertions"`
}
type fixedGoEvents struct {
	terminal   map[string]string
	incomplete bool
	pending    []byte
}

type fixedLogWriter struct {
	mu  sync.Mutex
	log *fixedGoLog
}

func (l *fixedLogWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.log.Write(p)
}

type fixedGoLog struct {
	file      *os.File
	left      int
	truncated bool
}

func (l *fixedGoLog) Write(p []byte) (int, error) {
	n := len(p)
	if n > l.left {
		l.truncated = true
		p = p[:l.left]
	}
	if len(p) > 0 {
		w, e := l.file.Write(p)
		l.left -= w
		if e != nil {
			return w, e
		}
		if w != len(p) {
			return w, io.ErrShortWrite
		}
	}
	return n, nil
}
func (e *fixedGoEvents) Write(p []byte) (int, error) {
	n := len(p)
	for _, b := range p {
		if b == '\n' {
			if len(e.pending) > 0 && !e.incomplete {
				var v struct{ Action, Package, Test string }
				if json.Unmarshal(e.pending, &v) != nil {
					e.incomplete = true
				} else if v.Test != "" && (v.Action == "pass" || v.Action == "fail" || v.Action == "skip") {
					key := v.Package + "/" + v.Test
					if prior := e.terminal[key]; prior != "" && prior != v.Action {
						e.incomplete = true
					}
					if len(e.terminal) >= 4096 {
						e.incomplete = true
					} else {
						e.terminal[key] = v.Action
					}
				}
			}
			e.pending = e.pending[:0]
		} else if len(e.pending) < 64<<10 {
			e.pending = append(e.pending, b)
		} else {
			e.incomplete = true
		}
	}
	return n, nil
}
func (e *fixedGoEvents) conclusion(tests []string, exit *int, stable bool) string {
	if !stable || exit == nil || e.incomplete || len(e.pending) != 0 || len(tests) == 0 {
		return "blocked"
	}
	if *exit != 0 {
		for _, t := range tests {
			if e.terminal[t] == "fail" {
				return "failed"
			}
		}
		return "blocked"
	}
	for _, t := range tests {
		if e.terminal[t] != "pass" {
			return "blocked"
		}
	}
	return "passed"
}

func fixedGoEnvironment(ctx context.Context, executable string) (string, error) {
	b, e := exec.CommandContext(ctx, executable, "version").Output()
	if e != nil {
		return "", e
	}
	fields := strings.Fields(string(b))
	if len(fields) != 4 || fields[0] != "go" || fields[1] != "version" || fields[3] != runtime.GOOS+"/"+runtime.GOARCH || !strings.HasPrefix(fields[2], "go") {
		return "", errors.New("unrecognized configured Go toolchain")
	}
	for _, r := range fields[2] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return "", errors.New("unrecognized configured Go version")
		}
	}
	if len(fields[2]) > 28 {
		return "", errors.New("configured Go version is too long")
	}
	return runtime.GOOS + "-" + runtime.GOARCH + "-" + fields[2], nil
}

// Real before-command/after-command Core clocks. The 6-second total bound
// deliberately limits this prototype to small configured suites. Longer
// checks must use the existing workflow; never shorten or skip them.
func (d *dispatchRun) fixedGoRunner(hostCtx context.Context, core mcpapi.AcceptanceCore, job dispatchJob, expected *kanban.CardDetail, dir, reviewedHead string, plan []fixedGoCheck) func(context.Context) (any, error) {
	var cached []fixedGoResult
	var attempted bool
	return func(ctx context.Context) (any, error) {
		if !job.review || expected == nil || hostCtx.Err() != nil || len(plan) == 0 || len(plan) > 2 {
			return nil, kanban.ErrInvalidInput
		}
		if _, err := d.checkDispatchInputs(ctx, job, expected); err != nil {
			return nil, err
		}
		if attempted {
			if cached == nil {
				return nil, errors.New("fixed plan incomplete; preserve evidence and use normal test workflow")
			}
			return map[string]any{"complete": len(cached) == len(plan), "checks": cached}, nil
		}
		matrix, err := core.GetAcceptanceMatrix(ctx, job.id, nil)
		if err != nil {
			return nil, err
		}
		known := map[string]string{}
		for _, item := range matrix.Items {
			known[item.ID] = item.Assertion
		}
		for _, check := range plan {
			if !filepath.IsAbs(check.GoPath) || len(check.Assertions) == 0 {
				return nil, kanban.ErrInvalidInput
			}
			info, e := os.Stat(check.GoPath)
			if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
				return nil, kanban.ErrInvalidInput
			}
			seen := map[string]bool{}
			for _, a := range check.Assertions {
				if known[a.Criterion.ID] != a.Criterion.Assertion || a.Criterion.Assertion == "" || seen[a.Criterion.ID] || len(a.Tests) == 0 {
					return nil, kanban.ErrInvalidInput
				}
				seen[a.Criterion.ID] = true
			}
		}
		head, dirty, err := observeDispatchAcceptanceTarget(ctx, dir)
		if err != nil || dirty || head != reviewedHead {
			return nil, errors.New("fixed acceptance requires a clean review checkout; use normal test workflow")
		}
		attempted = true
		runCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		unlink := context.AfterFunc(hostCtx, cancel)
		defer unlink()
		for _, check := range plan {
			if runCtx.Err() != nil {
				return nil, errors.New("fixed plan exceeded bounded small-suite time; use normal test workflow")
			}
			if _, err = d.checkDispatchInputs(runCtx, job, expected); err != nil {
				return nil, err
			}
			rev, dirty, e := observeDispatchAcceptanceTarget(runCtx, dir)
			if e != nil || dirty || rev != head {
				return nil, errors.New("fixed acceptance checkout changed")
			}
			args := []string{"test", "-json", "-count=1"}
			name := "go-normal"
			if check.Race {
				args = append(args, "-race")
				name = "go-race"
			}
			args = append(args, "./...")
			environment, e := fixedGoEnvironment(runCtx, check.GoPath)
			if e != nil {
				return nil, e
			}
			target := kanban.AcceptanceTarget{Revision: head, Environment: environment, Binary: "not-applicable", Parameters: strings.Join(args, " ")}
			a := check.Assertions[0]
			scope := kanban.AcceptanceRunScope{CriterionID: a.Criterion.ID, Assertion: a.Criterion.Assertion, Target: target}
			add := []kanban.AcceptanceCriterion{}
			for _, v := range check.Assertions[1:] {
				add = append(add, v.Criterion)
			}
			logs := filepath.Join(d.sessions, "fixed-acceptance")
			if d.sessions == "" {
				return nil, errors.New("fixed acceptance requires isolated evidence storage")
			}
			if e = os.MkdirAll(logs, 0700); e != nil {
				return nil, e
			}
			logfile, e := os.CreateTemp(logs, "fixed-go-*.jsonl")
			if e != nil {
				return nil, e
			}
			defer logfile.Close()
			fenced := kanban.WithAcceptanceFence(runCtx, kanban.NewAcceptanceFence(expected, job.actor()))
			rows, e := core.StartAcceptanceBatch(fenced, job.actor(), kanban.StartAcceptanceBatchInput{CardID: job.id, Desktop: true, Runs: []kanban.AcceptanceBatchStart{{RequestID: uuid.NewString(), Command: name, Scope: "fixed-go-suite", Acceptance: scope, AdditionalAcceptance: add}}})
			if e != nil {
				return nil, e
			}
			cmd := exec.CommandContext(runCtx, check.GoPath, args...)
			cmd.Dir = dir
			configureDispatchProcess(cmd)
			cmd.WaitDelay = time.Second
			events := fixedGoEvents{terminal: map[string]string{}}
			log := &fixedGoLog{file: logfile, left: 4 << 20}
			// exec.Cmd serializes writes when Stdout and Stderr share a writer;
			// separate pipes use an explicitly locked log to preserve the bound.
			lockedLog := &fixedLogWriter{log: log}
			cmd.Stdout = io.MultiWriter(&events, lockedLog)
			cmd.Stderr = lockedLog
			runErr := cmd.Run()
			logOK := logfile.Sync() == nil && !log.truncated
			var exit *int
			if cmd.ProcessState != nil && runCtx.Err() == nil && cmd.ProcessState.ExitCode() >= 0 {
				exit = new(cmd.ProcessState.ExitCode())
				if runErr != nil && *exit == 0 {
					exit = nil
				}
			}
			// Leave reserved deadline time for the true interrupted result, never
			// complete/approve a stale lease using a detached context.
			if _, e = d.checkDispatchInputs(ctx, job, expected); e != nil {
				return nil, e
			}
			after, dirty, e := observeDispatchAcceptanceTarget(ctx, dir)
			stable := e == nil && !dirty && after == head && logOK && hostCtx.Err() == nil
			processExit := exit
			if hostCtx.Err() != nil {
				return nil, errDispatchSuperseded
			}
			if !stable {
				exit = nil
			}
			outcomes := map[string]string{}
			observations := []kanban.AcceptanceBatchObservation{}
			for i, a := range check.Assertions {
				outcome := events.conclusion(a.Tests, exit, stable)
				outcomes[a.Criterion.ID] = outcome
				if i > 0 {
					observations = append(observations, kanban.AcceptanceBatchObservation{CriterionID: a.Criterion.ID, Assertion: a.Criterion.Assertion, Outcome: outcome})
				}
			}
			summary := fmt.Sprintf("Configured independent %s, actual exit %v; checked exact configured test identities.", name, exit)
			// format pointer value, not its address
			if exit != nil {
				summary = fmt.Sprintf("Configured independent %s, exit %d; exact test identities checked.", name, *exit)
			}
			if !stable && processExit != nil {
				summary += fmt.Sprintf(" Actual process exit %d; proof unavailable because target or log changed.", *processExit)
			}
			summary += " Evidence log " + filepath.Base(logfile.Name()) + "."
			ids := make([]string, 0, len(outcomes))
			for id := range outcomes {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			for _, id := range ids {
				summary += " " + id + "=" + outcomes[id]
			}
			finalized, e := core.FinishAcceptanceBatch(kanban.WithAcceptanceFence(ctx, kanban.NewAcceptanceFence(expected, job.actor())), job.actor(), kanban.FinishAcceptanceBatchInput{CardID: job.id, Desktop: true, SourceBody: summary, Runs: []kanban.AcceptanceBatchFinish{{RunID: rows[0].RunID, ExitCode: exit, Interrupted: exit == nil, Scope: scope, Outcome: outcomes[scope.CriterionID], AdditionalEvidence: observations}}})
			if e != nil {
				return nil, e
			}
			cached = append(cached, fixedGoResult{RunID: rows[0].RunID, Race: check.Race, ExitCode: exit, State: finalized[0].State, Results: outcomes})
			if exit == nil {
				break
			}
		}
		return map[string]any{"complete": len(cached) == len(plan), "checks": cached}, nil
	}
}
