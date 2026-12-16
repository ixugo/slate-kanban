package desktop

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/pkg/gitgraph"
	"strings"
	"testing"
)

func TestGitGraph(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string { return mergeTestGit(t, dir, args...) }
	git("init", "-b", "main")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "Test")
	if rows, err := gitgraph.Read(t.Context(), dir, 200); err != nil || len(rows.Commits) != 0 {
		t.Fatal(rows, err)
	}
	mergeTestCommit(t, dir, "base", "a")
	git("switch", "-c", "task")
	branch := mergeTestCommit(t, dir, "任务", "b")
	git("tag", "v1")
	git("switch", "main")
	main := mergeTestCommit(t, dir, "master-file", "c")
	git("merge", "--no-ff", "task", "-m", "Merge task")
	before := git("rev-parse", "HEAD")
	history, err := gitgraph.Read(t.Context(), dir, 200)
	rows := history.Commits
	if err != nil || len(rows) != 4 || rows[0].ID != before || strings.Join(rows[0].Parents, ",") != main+","+branch || !strings.Contains(rows[0].Refs, "main") {
		t.Fatal(rows, err)
	}
	if git("rev-parse", "HEAD") != before || git("status", "--porcelain") != "" {
		t.Fatal("repository changed")
	}
	const origin = "http://127.0.0.1:7070"
	handler := wrapGitGraph(origin, "/graph", func(_ context.Context, id int64) (*kanban.BoardDetail, error) {
		if id != 7 {
			t.Fatal(id)
		}
		b := &kanban.BoardDetail{Board: new(kanban.Board)}
		b.ProjectPath = dir
		return b, nil
	}, http.NotFoundHandler())
	for _, local := range []bool{false, true} {
		r := httptest.NewRequest("POST", "/graph?board=7", nil)
		if local {
			r.RemoteAddr = "127.0.0.1:1234"
		}
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Slate-Desktop", "git-graph")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if local && (w.Code != 200 || !strings.Contains(w.Body.String(), "tag: refs/tags/v1")) || !local && w.Code != 404 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestGraphBranches(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string { return mergeTestGit(t, dir, args...) }
	git("init", "-b", "main")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "Test")
	base := mergeTestCommit(t, dir, "one", "a")
	act := func(action, branch, name, id, current, want string) {
		t.Helper()
		err := gitgraph.Apply(t.Context(), dir, gitgraph.Change{Action: action, Branch: branch, Name: name, Commit: id, Current: current})
		if (want == "" && err != nil) || (want != "" && (err == nil || err.Error() != want)) {
			t.Fatalf("%s: %v", action, err)
		}
	}
	act("create", "", "--foo", base, "main", "invalid")
	act("create", "", "topic/demo", base, "main", "")
	act("rename", "topic/demo", "topic/dev", base, "main", "")
	act("switch", "topic/dev", "", base, "main", "")
	act("switch", "main", "", base, "main", "stale")
	tip := mergeTestCommit(t, dir, "two", "b")
	act("switch", "main", "", base, "topic/dev", "")
	act("delete", "topic/dev", "", tip, "main", "unmerged")
	act("create", "", "old", base, "main", "")
	act("delete", "old", "", base, "main", "")
	if err := os.WriteFile(filepath.Join(dir, "untracked"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	act("switch", "topic/dev", "", tip, "main", "dirty")
	if git("branch", "--show-current") != "main" {
		t.Fatal("unexpected checkout")
	}
}

func TestGitGraphDateOrderInterleavesBranches(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string { return mergeTestGit(t, dir, args...) }
	git("init", "-b", "main")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "Test")
	commit := func(name, date string) {
		t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T"+date+":00Z")
		git("commit", "--allow-empty", "-m", name)
	}
	commit("base", "10:00")
	commit("main-1", "11:00")
	git("switch", "-c", "side", "HEAD~1")
	commit("side-1", "12:00")
	git("switch", "main")
	commit("main-2", "13:00")
	history, err := gitgraph.Read(t.Context(), dir, 200)
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, c := range history.Commits {
		subjects = append(subjects, c.Subject)
	}
	if got := strings.Join(subjects, ","); got != "main-2,side-1,main-1,base" {
		t.Fatal(got)
	}
}
