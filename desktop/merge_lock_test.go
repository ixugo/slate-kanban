package desktop

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestMergeLockScope 验证同仓库的关联工作树必须排队，其他仓库可以独立合并。
func TestMergeLockScope(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	_, dir := newMergeTestCard(t, core, human, board, flow)
	other := t.TempDir()
	mergeTestGit(t, other, "init")
	lock, err := lockMerge(t.Context(), board.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := lock.Unlock(); err != nil {
			t.Error(err)
		}
	}()
	second, err := lockMerge(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Unlock(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if _, err := lockMerge(ctx, dir); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("同一仓库未排队: %v", err)
	}
}

// TestMergeWaitRechecksApproval 在另一个合并释放项目锁之后才允许复核，失效审批不得启动脚本。
func TestMergeWaitRechecksApproval(t *testing.T) {
	_, _, board, _ := setupMergeTest(t)
	lock, err := lockMerge(t.Context(), board.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	expired := errors.New("审批失效")
	result := make(chan error, 1)
	go func() {
		_, err := runIntegrateChecked(ctx, board.ProjectPath, nil, 1, func() error { return expired }, "apply")
		result <- err
	}()
	select {
	case err := <-result:
		t.Errorf("在锁释放前执行了复核 %v", err)
		if err := lock.Unlock(); err != nil {
			t.Error(err)
		}
		return
	case <-time.After(150 * time.Millisecond):
	}
	if err := lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, expired) {
		t.Fatalf("未按新状态拒绝合入 %v", err)
	}
}
