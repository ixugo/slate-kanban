//go:build !windows

package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDesktopVersionedNodeDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("NVM_DIR", "")
	t.Setenv("PATH", home)
	for id, path := range map[string]string{"codex": ".nvm/versions/node/v24.1.0/bin", "claude": ".local/share/fnm/node-versions/v22.1.0/installation/bin", "pi": ".local/share/mise/installs/node/24/bin"} {
		dir := filepath.Join(home, path)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for name, script := range map[string]string{id: "#!/usr/bin/env node\n", "node": "#!/bin/sh\necho ready\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
		}
		exe, err := lookupDesktopHostIn(id, desktopToolDirsWithSystem(nil))
		if err != nil || exe != filepath.Join(dir, id) {
			t.Fatal(exe, err)
		}
		cmd := exec.Command(exe)
		cmd.Env = []string{"PATH=" + desktopHostPath(exe)}
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "ready\n" {
			t.Fatal(string(out), err)
		}
	}
}
