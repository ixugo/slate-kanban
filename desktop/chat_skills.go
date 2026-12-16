package desktop

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
)

const maxChatSkillBytes = 48 << 10
const maxChatSkillsPerTurn = 4

type chatSkill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
	body        string
}

func readChatSkill(path, fallback, source string) (chatSkill, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxChatSkillBytes {
		return chatSkill{}, false
	}
	file, err := os.Open(path)
	if err != nil {
		return chatSkill{}, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxChatSkillBytes+1))
	if err != nil || len(raw) > maxChatSkillBytes {
		return chatSkill{}, false
	}
	body := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	meta := struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}{}
	if after, hasHeader := strings.CutPrefix(body, "---\n"); hasHeader {
		header, content, ok := strings.Cut(after, "\n---\n")
		if !ok || yaml.Unmarshal([]byte(header), &meta) != nil {
			return chatSkill{}, false
		}
		body = strings.TrimSpace(content)
	}
	name := strings.TrimSpace(meta.Name)
	if name == "" {
		name = fallback
	}
	if name == "" || len(name) > 128 || strings.ContainsAny(name, "\n\r\t") || body == "" {
		return chatSkill{}, false
	}
	return chatSkill{Name: name, Description: clipChatText(strings.TrimSpace(meta.Description), 200), Source: source, body: body}, true
}

func localChatSkills(home string) []chatSkill {
	result := []chatSkill{}
	if home == "" {
		return result
	}
	seen := map[string]bool{}
	for _, source := range []string{"agents", "claude", "codex"} {
		root, err := filepath.EvalSymlinks(filepath.Join(home, "."+source, "skills"))
		if err != nil {
			continue
		}
		directories := 0
		add := func(path string) {
			skill, ok := readChatSkill(path, filepath.Base(filepath.Dir(path)), source)
			if !ok {
				return
			}
			key := strings.ToLower(skill.Name)
			if !seen[key] {
				seen[key] = true
				result = append(result, skill)
			}
		}
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				// Bundled examples and assets should not exhaust the discovery budget.
				directories++
				if directories > 4096 {
					return fs.SkipAll
				}
				rel, err := filepath.Rel(root, path)
				if err != nil || strings.Count(rel, string(filepath.Separator)) >= 8 {
					return fs.SkipDir
				}
				return nil
			}
			if entry.Name() == "SKILL.md" {
				add(path)
			} else if entry.Type()&fs.ModeSymlink != 0 {
				// Skill managers commonly symlink a single installed skill.
				add(filepath.Join(path, "SKILL.md"))
			}
			return nil
		})
	}
	slices.SortFunc(result, func(a, b chatSkill) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return result
}

func chatSkillContext(names []string, home string) (string, error) {
	if len(names) == 0 {
		return "", nil
	}
	if len(names) > maxChatSkillsPerTurn {
		return "", errors.New("too many selected skills")
	}
	selected := make(map[string]chatSkill, len(names))
	for _, skill := range localChatSkills(home) {
		selected[strings.ToLower(skill.Name)] = skill
	}
	var content strings.Builder
	seen := map[string]bool{}
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		if seen[key] {
			continue
		}
		skill, exists := selected[key]
		if !exists {
			return "", fmt.Errorf("local skill %q is unavailable", clipChatText(name, 128))
		}
		seen[key] = true
		fmt.Fprintf(&content, "\n\n### Local skill: %s\n%s", skill.Name, skill.body)
	}
	return content.String(), nil
}

func chatHomeDir() string {
	home, _ := os.UserHomeDir()
	return home
}
