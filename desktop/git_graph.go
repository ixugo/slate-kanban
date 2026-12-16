package desktop

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"strconv"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/pkg/gitgraph"
)

func wrapGitGraph(origin, endpoint string, board func(context.Context, int64) (*kanban.BoardDetail, error), next http.Handler) http.Handler {
	var writes sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != endpoint {
			next.ServeHTTP(w, r)
			return
		}
		if !desktopLocalPeer(r) || r.Method != http.MethodPost || r.Header.Get("Origin") != origin || r.Header.Get("X-Slate-Desktop") != "git-graph" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		id, err := strconv.ParseInt(r.URL.Query().Get("board"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "invalid board", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		b, err := board(ctx, id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if b.ProjectPath == "" {
			http.Error(w, "missing path", 422)
			return
		}
		if r.URL.Query().Has("action") {
			var change gitgraph.Change
			if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 8192), &change, json.RejectUnknownMembers(true)); err != nil {
				http.Error(w, "invalid", 400)
				return
			}
			writes.Lock()
			defer writes.Unlock()
			if err := gitgraph.Apply(ctx, b.ProjectPath, change); err != nil {
				http.Error(w, err.Error(), 409)
				return
			}
			w.WriteHeader(204)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit < 200 || limit > 5000 {
			limit = 200
		}
		snapshot, err := gitgraph.Read(ctx, b.ProjectPath, limit)
		if err != nil {
			http.Error(w, "cannot read repository", 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, snapshot)
	})
}
