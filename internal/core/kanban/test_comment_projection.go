package kanban

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The old transaction generated this exact aggregate line immediately
// before its first registered checkpoint. Only that position and exact
// generated syntax are recognized, never arbitrary prose about test timing.
var legacyTestStats = regexp.MustCompile(`^\*\*测试统计\*\* 累计 [0-9]+ 次，重复 [0-9]+\.[0-9]%，主动复跑 [0-9]+ 次，已结束跨度 [0-9]+s，并行重叠 [0-9]+s。(?:[A-Za-z0-9][A-Za-z0-9_.-]{0,47} [0-9]+s(?:、[A-Za-z0-9][A-Za-z0-9_.-]{0,47} [0-9]+s)*(?:、其余见 get_test_runs)?)?$`)

const RegisteredTestReference = "Registered test checkpoints; use get_test_runs or the original comment ID if actual timing details are needed."

func registeredTestFields(c *Comment) (map[string]json.RawMessage, []string) {
	if c == nil || c.AuthorKind != string(ActorAgent) || c.Ext == "" {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(c.Ext), &fields) != nil {
		return nil, nil
	}
	var lines []string
	if json.Unmarshal(fields[testExtKey], &lines) != nil || len(lines) == 0 {
		return nil, nil
	}
	for _, line := range lines {
		if _, err := parseTestRun(line); err != nil {
			return nil, nil
		}
	}
	return fields, lines
}

// RegisteredTestCount identifies trusted machine checkpoint metadata for the
// historical index. Unknown/malformed metadata remains visible.
func RegisteredTestCount(c *Comment) int {
	_, lines := registeredTestFields(c)
	return len(lines)
}

// ProjectRegisteredTestComment is only for default agent context. It does
// not alter raw comment/metadata storage, explicit comment-ID/paged queries,
// feedback fences, or CardTestRuns. Human and unregistered data are untouched.
func ProjectRegisteredTestComment(c *Comment) *Comment {
	fields, records := registeredTestFields(c)
	if len(records) == 0 {
		return c
	}
	matched := map[string]bool{}
	for _, raw := range records {
		row := strings.Fields(raw)
		matched[testPrefix+" "+strings.Join(row, " ")] = true
		row[1] = row[1][:6]
		matched[testPrefix+" "+strings.Join(row, " ")] = true
	}
	lines := strings.Split(c.Body, "\n")
	plain := map[int]bool{}
	for _, i := range plainCommentLines(lines) {
		plain[i] = true
	}
	remove := map[int]bool{}
	for i := range plain {
		if !matched[strings.Join(strings.Fields(lines[i]), " ")] {
			continue
		}
		remove[i] = true
		if i >= 2 && plain[i-2] && plain[i-1] && strings.TrimSpace(lines[i-1]) == "" && legacyTestStats.MatchString(strings.TrimSpace(lines[i-2])) {
			remove[i-2], remove[i-1] = true, true
		}
	}
	copy := *c
	delete(fields, testExtKey)
	if len(fields) == 0 {
		copy.Ext = ""
	} else if raw, err := json.Marshal(fields); err == nil {
		copy.Ext = string(raw)
	} else {
		return c
	}
	if len(remove) > 0 {
		kept := make([]string, 0, len(lines)-len(remove))
		for i, line := range lines {
			if !remove[i] {
				kept = append(kept, line)
			}
		}
		copy.Body = strings.TrimSpace(strings.Join(kept, "\n"))
	}
	if strings.TrimSpace(copy.Body) == "" {
		copy.Body = fmt.Sprintf("[%s Comment ID %d.]", RegisteredTestReference, c.ID)
	}
	return &copy
}

func projectRegisteredTestComments(rows []*Comment) []*Comment {
	result := make([]*Comment, len(rows))
	for i, row := range rows {
		result[i] = ProjectRegisteredTestComment(row)
	}
	return result
}
