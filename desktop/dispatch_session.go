package desktop

import (
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slate-kanban/internal/web/mcpapi"
	"strings"
	"sync/atomic"
	"uuid"
)

type dispatchSession struct {
	dual              bool   // pinned app-server mode; independent native role session
	dualAutomatic     bool   // automatic pin must preserve actual worktree tool capability
	peerOnly          bool   // clarification only, no development/review verdict
	prepareURL        string // 辅助阶段的单卡 MCP 入口。
	reviewURL         string
	resultURL         string
	resultTool        *mcpapi.ResultTool
	stopTools         func()
	resultBudget      int
	structuredReceipt bool
	reviewReceipt     bool
	guardReceipt      bool
	prepareTools      []string
	mustResume        bool // continuation cannot start a new native session
	receiptOnly       bool // 格式纠正阶段沿用同一会话，只读既有证据。
	requireScope      bool // 仅新派发的正式研发会话校验交付范围，历史回执保持兼容。
	dir               string
	name              string
	taskContext       string
	contextAnchor     string
	expectedNative    string
	promptCompacted   *atomic.Bool
	sentPromptAnchor  *dispatchPromptAnchor
	nativeDelivery    *dispatchNativeDelivery
	deliveredNative   *string
}

// taskDispatchSession 按项目、任务、阶段和工具保存会话，续接时仍由当前工程师配置指定模型和 effort。
func taskDispatchSession(root string, job dispatchJob, key string) (dispatchSession, error) {
	if root == "" {
		return dispatchSession{}, nil
	}
	dirKey, err := keyForBranch(strings.ToLower(key))
	if err != nil {
		return dispatchSession{}, err
	}
	stage := "development"
	if job.review {
		stage = "review"
	}
	project := sha256.Sum256([]byte(filepath.Clean(job.project)))
	dir := filepath.Join(root, fmt.Sprintf("%x", project[:8]), dirKey, stage, job.profile.Host)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return dispatchSession{}, err
	}
	return dispatchSession{dir: dir, name: key + " · " + stage}, nil
}

func (s dispatchSession) priorThread() (string, error) {
	if s.dir == "" {
		return "", nil
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, "thread-id"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(raw))
	if _, err := uuid.Parse(id); err != nil {
		return "", fmt.Errorf("stored host session ID is invalid: %w", err)
	}
	return id, nil
}

func (s dispatchSession) rememberThread(id string) error {
	if s.dir == "" || id == "" {
		return nil
	}
	if _, err := uuid.Parse(id); err != nil {
		return fmt.Errorf("host returned an invalid session ID: %w", err)
	}
	prev, err := s.priorThread()
	if err != nil {
		return err
	}
	if prev != "" {
		if prev != id {
			return errUnconfirmedRun
		}
		return nil
	}
	tmp, err := os.CreateTemp(s.dir, ".thread-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(id)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, "thread-id"))
}

func (s dispatchSession) piArgs(host string) ([]string, error) {
	if s.dir == "" {
		return []string{"--no-session"}, nil
	}
	directory := filepath.Join(s.dir, "conversations")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	args := []string{"--session-dir", directory}
	if len(entries) > 0 {
		if s.structuredReceipt {
			if _, ok := singlePiConversation(s.dir); !ok {
				return nil, errors.Join(errUnconfirmedRun, errHostNoSession)
			}
		}
		args = append(args, "--continue")
	} else if s.mustResume {
		return nil, errors.Join(errUnconfirmedRun, errHostNoSession)
	}
	if host == "pi" {
		args = append(args, "--name", s.name)
	}
	return args, nil
}

func (s dispatchSession) hasConversation(host string) bool {
	if host == "codex" || host == "claude" {
		id, err := s.priorThread()
		return err == nil && id != ""
	}
	entries, err := os.ReadDir(filepath.Join(s.dir, "conversations"))
	return err == nil && len(entries) > 0
}

func codexThreadID(events string) string {
	for line := range strings.SplitSeq(events, "\n") {
		var event struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
		}
		if json.Unmarshal([]byte(line), &event) == nil && event.Type == "thread.started" {
			return event.ThreadID
		}
	}
	return ""
}
