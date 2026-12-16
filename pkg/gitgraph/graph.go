// Package gitgraph reads local Git history and manages local branches without a shell.
package gitgraph

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Snapshot struct {
	Commits  []Commit          `json:"commits"`
	Branches map[string]string `json:"branches"`
	Current  string            `json:"current"`
}

func Read(ctx context.Context, dir string, limit int) (Snapshot, error) {
	run, err := openGraph(ctx, dir)
	if err != nil {
		return Snapshot{}, err
	}
	if limit < 1 || limit > 5000 {
		return Snapshot{}, errors.New("invalid limit")
	}
	commits, err := run.history(limit)
	if err != nil {
		return Snapshot{}, err
	}
	branches, err := run.branches()
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{commits, branches, run.current()}, nil
}

// Apply rechecks the selected local ref and the active branch before writing.
func Apply(ctx context.Context, dir string, c Change) error {
	run, err := openGraph(ctx, dir)
	if err != nil {
		return errors.New("repository")
	}
	return run.change(c)
}

type Commit struct {
	ID        string   `json:"id"`
	Parents   []string `json:"parents"`
	Refs      string   `json:"refs"`
	Author    string   `json:"author"`
	Timestamp int64    `json:"timestamp"`
	Subject   string   `json:"subject"`
}

type graphRepo func(...string) (string, error)

func openGraph(ctx context.Context, dir string) (graphRepo, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("invalid project path")
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "--no-optional-locks"}, args...)...)
		cmd.Dir = dir
		for _, v := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(v), "GIT_") {
				cmd.Env = append(cmd.Env, v)
			}
		}
		cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0")
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			return "", err
		}
		if err = cmd.Start(); err != nil {
			return "", err
		}
		const maxBytes = 4 << 20
		data, err := io.ReadAll(io.LimitReader(pipe, maxBytes+1))
		if err != nil || len(data) > maxBytes {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return "", errors.New("cannot read git output within limit")
		}
		return strings.ToValidUTF8(string(data), "�"), cmd.Wait()
	}
	root, err := run("rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	project, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	top, err := os.Stat(strings.TrimRight(root, "\r\n"))
	if err != nil || !os.SameFile(project, top) {
		return nil, errors.New("not a repository root")
	}
	return run, nil
}

func (run graphRepo) history(limit int) ([]Commit, error) {
	args := []string{"log", "--no-show-signature", "--no-color", "--date-order", "--max-count=" + strconv.Itoa(limit), "--branches", "--remotes", "--tags", "--decorate=full", "-z", "--format=%H%x00%P%x00%D%x00%an%x00%at%x00%s"}
	if _, err := run("rev-parse", "--verify", "HEAD"); err == nil {
		args = append(args, "HEAD")
	}
	data, err := run(append(args, "--")...)
	if err != nil {
		return nil, err
	}
	rows := make([]Commit, 0)
	if data == "" {
		return rows, nil
	}
	fields := strings.Split(strings.TrimSuffix(data, "\x00"), "\x00")
	if len(fields)%6 != 0 {
		return nil, errors.New("invalid git history")
	}
	for len(fields) > 0 {
		timestamp, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil {
			return nil, err
		}
		rows = append(rows, Commit{fields[0], strings.Fields(fields[1]), fields[2], fields[3], timestamp, fields[5]})
		fields = fields[6:]
	}
	return rows, nil
}

type Change struct {
	Action  string `json:"action"`
	Branch  string `json:"branch"`
	Name    string `json:"name"`
	Commit  string `json:"commit"`
	Current string `json:"current"`
}

func (run graphRepo) current() string {
	ref, _ := run("symbolic-ref", "--quiet", "HEAD")
	return strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
}

func (run graphRepo) branches() (map[string]string, error) {
	raw, err := run("for-each-ref", "--format=%(refname:strip=2) %(objectname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for line := range strings.Lines(raw) {
		if name, id, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			refs[name] = id
		}
	}
	return refs, nil
}

var graphOID = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")

func (run graphRepo) change(c Change) error {
	invalid := errors.New("invalid")
	stale := errors.New("stale")
	if !graphOID.MatchString(c.Commit) {
		return invalid
	}
	if run.current() != c.Current {
		return stale
	}
	refs, err := run.branches()
	if err != nil {
		return stale
	}
	if c.Action != "create" && refs[c.Branch] != c.Commit {
		return stale
	}
	if c.Action == "create" || c.Action == "rename" {
		if c.Name == "" || strings.HasPrefix(c.Name, "-") || strings.HasPrefix(c.Name, "@{") || c.Name == "HEAD" || refs[c.Name] != "" {
			return invalid
		}
		if _, err := run("check-ref-format", "refs/heads/"+c.Name); err != nil {
			return invalid
		}
	}
	if strings.HasPrefix(c.Branch, "-") {
		return invalid
	}
	switch c.Action {
	case "create":
		_, err = run("branch", "--no-track", "--", c.Name, c.Commit)
	case "switch":
		if status, e := run("status", "--porcelain", "--untracked-files=normal"); e != nil || status != "" {
			return errors.New("dirty")
		}
		_, err = run("switch", "--no-guess", "--", c.Branch)
	case "rename":
		_, err = run("branch", "-m", "--", c.Branch, c.Name)
	case "delete":
		if c.Branch == c.Current {
			return invalid
		}
		if _, err = run("merge-base", "--is-ancestor", c.Commit, "HEAD"); err != nil {
			return errors.New("unmerged")
		}
		_, err = run("branch", "-d", "--", c.Branch)
	default:
		return invalid
	}
	if err != nil {
		return errors.New("failed")
	}
	return nil
}
