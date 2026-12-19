package desktop

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

// 竞争锁时短暂让出执行时间，避免其他合并占用 CPU。
const mergeLockInterval = 100 * time.Millisecond

// lockMerge 用共享 Git 目录排队，让不同进程和关联工作树共用同一把锁。
// 脚本自己的文件锁仍保护绕过桌面端直接运行的命令。
func lockMerge(ctx context.Context, project string) (*flock.Flock, error) {
	common, err := gitOutput(ctx, project, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(common) {
		return nil, errors.New("无法定位 Git 公共目录")
	}
	lock := flock.New(filepath.Join(common, "slate-merge.lock"))
	ok, err := lock.TryLockContext(ctx, mergeLockInterval)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("等待项目合并锁失败")
	}
	return lock, nil
}
