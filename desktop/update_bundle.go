package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// prepareMacUpdate stages the complete bundle on the target filesystem before
// quitting. A detached helper replaces it only after the running process exits.
func prepareMacUpdate(ctx context.Context, image string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if !strings.HasSuffix(app, ".app") || filepath.Base(filepath.Dir(exe)) != "MacOS" {
		return errors.New("请将 Slate 安装到可写的应用程序目录后重试")
	}
	stage, err := os.MkdirTemp(filepath.Dir(app), ".slate-update-")
	if err != nil {
		return fmt.Errorf("应用程序目录不可写: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(stage)
		}
	}()
	mount := filepath.Join(stage, "mount")
	if err = os.Mkdir(mount, 0700); err != nil {
		return err
	}
	if output, err := exec.CommandContext(ctx, "/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mount, image).CombinedOutput(); err != nil {
		return fmt.Errorf("挂载更新失败: %w: %s", err, output)
	}
	defer func() { _ = exec.Command("/usr/bin/hdiutil", "detach", mount).Run() }()
	source := filepath.Join(mount, "Slate.app")
	if output, err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", source).CombinedOutput(); err != nil {
		return fmt.Errorf("更新应用签名校验失败: %w: %s", err, output)
	}
	fresh := filepath.Join(stage, "Slate.app")
	if output, err := exec.CommandContext(ctx, "/usr/bin/ditto", source, fresh).CombinedOutput(); err != nil {
		return fmt.Errorf("复制更新失败: %w: %s", err, output)
	}
	script := filepath.Join(stage, "install.sh")
	if err = os.WriteFile(script, []byte(macUpdateScript), 0700); err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(stage, "install.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command("/bin/sh", script, strconv.Itoa(os.Getpid()), app, fresh, stage)
	cmd.Stdout = log
	cmd.Stderr = log
	if err = cmd.Start(); err != nil {
		return err
	}
	keep = true
	go func() { _ = cmd.Wait() }()
	return nil
}

const macUpdateScript = `#!/bin/sh
set -eu
pid="$1"
target="$2"
fresh="$3"
stage="$4"
backup="$stage/previous.app"
# Do not replace a running app. Time out instead of waiting forever.
count=0
while /bin/kill -0 "$pid" 2>/dev/null; do
 count=$((count+1))
 [ "$count" -lt 120 ] || exit 1
 /bin/sleep 1
done
/bin/mv "$target" "$backup"
if ! /bin/mv "$fresh" "$target"; then
 /bin/mv "$backup" "$target"
 /usr/bin/open "$target"
 exit 1
fi
if ! /usr/bin/open "$target"; then
 /bin/mv "$target" "$fresh"
 /bin/mv "$backup" "$target"
 /usr/bin/open "$target"
 exit 1
fi
/bin/rm -rf "$stage"
`
