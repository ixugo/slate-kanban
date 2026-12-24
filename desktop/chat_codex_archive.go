package desktop

import (
	"context"
	"database/sql"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "github.com/glebarez/sqlite" // registers the project's existing SQLite driver
)

// Codex may record archive status in its local indexed state before the
// rollout moves to archived_sessions. Consult only the native IDs currently
// being listed, never the thread body, account, or other state columns.
func hideArchivedCodexChats(roots []chatSourceRoot, items []chatHistoryItem) []chatHistoryItem {
	hidden := map[string]bool{}
	for _, root := range roots {
		if root.host != "codex" || !filepath.IsAbs(root.path) || filepath.Base(root.path) != "sessions" {
			continue
		}
		ids := map[string]bool{}
		for _, item := range items {
			if item.Host != "codex" || item.NativeID == "" {
				continue
			}
			rel, err := filepath.Rel(root.path, item.path)
			if err == nil && filepath.IsLocal(rel) && rel != "." {
				ids[item.NativeID] = true
			}
		}
		if len(ids) == 0 {
			continue
		}
		path := codexStatePath(filepath.Dir(root.path))
		if path != "" {
			readCodexArchivedIDs(path, slices.Sorted(maps.Keys(ids)), hidden)
		}
	}
	return slices.DeleteFunc(items, func(item chatHistoryItem) bool {
		return item.Host == "codex" && hidden[item.NativeID]
	})
}

// Prefer only the newest recognized numeric state database. Reading an
// obsolete migration database could hide a session that has since been
// restored. Missing/unsupported state falls back to the rollout locations.
func codexStatePath(home string) string {
	entries, err := os.ReadDir(home)
	if err != nil {
		return ""
	}
	var path string
	version := -1
	for _, entry := range entries {
		part, ok := strings.CutPrefix(entry.Name(), "state_")
		if !ok {
			continue
		}
		part, ok = strings.CutSuffix(part, ".sqlite")
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		n, err := strconv.Atoi(part)
		if err == nil && n >= 0 && strconv.Itoa(n) == part && n > version {
			version = n
			path = filepath.Join(home, entry.Name())
		}
	}
	return path
}

func readCodexArchivedIDs(path string, ids []string, hidden map[string]bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	// Do not use immutable=1: Codex may have just committed its archive
	// flag in the WAL. mode=ro and query_only prevent data modifications.
	dsn := "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(100)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	// Keep parameter lists bounded for older SQLite versions.
	for batch := range slices.Chunk(ids, 400) {
		arguments := make([]any, len(batch))
		for i, id := range batch {
			arguments[i] = id
		}
		query := "SELECT id FROM threads WHERE archived=1 AND id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",") + ")"
		rows, err := db.QueryContext(ctx, query, arguments...)
		if err != nil {
			return
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				break
			}
			hidden[id] = true
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return
		}
	}
}
