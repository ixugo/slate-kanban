package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Additional export sources are deliberately local, user-selected paths.
// Never discover browser storage, cookies, tokens, or account credentials.
type chatExportSources struct {
	ChatGPT   string `json:"chatgpt"`
	ClaudeWeb string `json:"claude_web"`
}

type chatSourceSettings struct {
	Selected  chatExportSources   `json:"selected"`
	Automatic map[string][]string `json:"automatic"`
}

func loadChatExportSources(config string) chatExportSources {
	var sources chatExportSources
	file, err := os.Lstat(filepath.Join(config, "chat-history-sources.json"))
	if err != nil || !file.Mode().IsRegular() || file.Size() > 16<<10 {
		return sources
	}
	raw, err := os.ReadFile(filepath.Join(config, "chat-history-sources.json"))
	if err != nil || json.Unmarshal(raw, &sources) != nil {
		return chatExportSources{}
	}
	// Existing settings may temporarily point to a missing export; still
	// restore the path so a subsequently placed file is picked up.
	if !filepath.IsAbs(sources.ChatGPT) {
		sources.ChatGPT = ""
	}
	if !filepath.IsAbs(sources.ClaudeWeb) {
		sources.ClaudeWeb = ""
	}
	return sources
}

func normalizeChatExportSource(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	if !filepath.IsAbs(path) || len(path) > 4096 {
		return "", fmt.Errorf("select an absolute export path")
	}
	path = filepath.Clean(path)
	home, _ := os.UserHomeDir()
	if path == filepath.Dir(path) || path == filepath.Clean(home) {
		return "", fmt.Errorf("select a dedicated export folder, not a filesystem root or home directory")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("export path does not exist or cannot be read")
	}
	if !info.IsDir() && (!info.Mode().IsRegular() || !chatExportPath(path)) {
		return "", fmt.Errorf("select an official conversations JSON, ZIP export, or dedicated folder")
	}
	return path, nil
}

func (s chatExportSources) roots() []chatSourceRoot {
	return []chatSourceRoot{{"chatgpt", s.ChatGPT}, {"claude-web", s.ClaudeWeb}}
}

func (b *chatBridge) sourceSettings() chatSourceSettings {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := chatSourceSettings{Selected: b.exportSources, Automatic: map[string][]string{"chatgpt": {}, "claude-web": {}}}
	for _, root := range b.roots {
		if isChatExportHost(root.host) && filepath.IsAbs(root.path) {
			result.Automatic[root.host] = append(result.Automatic[root.host], root.path)
		}
	}
	return result
}

func (b *chatBridge) saveExportSources(s chatExportSources) error {
	var err error
	if s.ChatGPT, err = normalizeChatExportSource(s.ChatGPT); err != nil {
		return err
	}
	if s.ClaudeWeb, err = normalizeChatExportSource(s.ClaudeWeb); err != nil {
		return err
	}
	if b.config == "" {
		return fmt.Errorf("local configuration directory unavailable")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(b.config, ".chat-history-sources-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(b.config, "chat-history-sources.json")); err != nil {
		return err
	}
	b.exportSources = s
	b.indexed = time.Time{}
	b.items = nil
	b.indexCache = nil
	return nil
}
