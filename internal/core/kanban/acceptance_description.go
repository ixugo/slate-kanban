package kanban

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var acceptanceHeading = regexp.MustCompile(`^ {0,3}(#{1,6})[ \t]+(.+?)\s*$`)
var acceptanceBullet = regexp.MustCompile(`^[ \t]*(?:[-*+]\s+|[0-9]+[.)、]\s*)(.+)$`)
var descriptionAcceptanceID = regexp.MustCompile(`^ac-[0-9a-f]{32}$`)
var acceptanceCheckbox = regexp.MustCompile(`^\[[ xX]\]\s+`)

func acceptanceHeadingName(s string) bool {
	s = strings.TrimSpace(strings.Trim(s, "#"))
	s = strings.TrimSpace(strings.Trim(s, "*_"))
	s = strings.TrimSpace(strings.TrimRight(s, ":："))
	s = strings.TrimSpace(strings.Trim(s, "*_"))
	s = strings.ToLower(s)
	switch s {
	case "验收", "验收标准", "验收项", "验收条件", "验收要求", "验收清单", "驗收", "驗收標準", "驗收項", "驗收條件", "驗收要求", "驗收清單", "验证项", "驗證項", "acceptance", "acceptance criteria", "acceptance checks":
		return true
	}
	return false
}

// Only explicit Markdown acceptance sections are interpreted. No inference
// from implementation steps/prose, and no parsing code-fence examples.
func descriptionAcceptance(description string) (items []AcceptanceCriterion, omitted int) {
	level := 0
	var fence string
	var fenceLength int
	var pending []string
	flush := func() {
		if len(pending) == 0 {
			return
		}
		assertion := strings.TrimSpace(strings.Join(pending, " "))
		pending = nil
		// Stable ID is the exact assertion, not its ordinal position.
		hash := sha256.Sum256([]byte(assertion))
		criterion := AcceptanceCriterion{ID: fmt.Sprintf("ac-%x", hash[:16]), Assertion: assertion}
		if err := validateAcceptanceCriterion(criterion); err != nil {
			omitted++
			return
		}
		if !slices.Contains(items, criterion) {
			items = append(items, criterion)
		}
	}
	for line := range strings.SplitSeq(description, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			marker := trim[:1]
			length := len(trim) - len(strings.TrimLeft(trim, marker))
			if fence == "" {
				fence, fenceLength = marker, length
			} else if fence == marker && length >= fenceLength && strings.TrimSpace(trim[length:]) == "" {
				fence, fenceLength = "", 0
			}
			continue
		}
		if fence != "" {
			continue
		}
		if heading := acceptanceHeading.FindStringSubmatch(line); heading != nil {
			flush()
			if acceptanceHeadingName(heading[2]) {
				level = len(heading[1])
			} else if level < 0 || level > 0 && len(heading[1]) <= level {
				level = 0
			}
			continue
		}
		if acceptanceHeadingName(trim) {
			flush()
			level = -1
			continue
		}
		if level == 0 || trim == "" {
			continue
		}
		if matches := acceptanceBullet.FindStringSubmatch(line); matches != nil {
			flush()
			pending = []string{strings.TrimSpace(acceptanceCheckbox.ReplaceAllString(matches[1], ""))}
			continue
		}
		if len(pending) != 0 && (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")) {
			// A continued Markdown list item is one assertion; retain its
			// trailing conditions rather than silently truncating them.
			pending = append(pending, trim)
			continue
		}
		flush()
		if level < 0 {
			level = 0
		}
	}
	flush()
	return items, omitted
}

// Agents may add explicit acceptance assertions, but cannot remove or amend
// existing requirements by editing the description (same boundary as Put).
func checkDescriptionAcceptanceChange(actor Actor, before, after string) error {
	if !actor.IsAgent() {
		return nil
	}
	old, _ := descriptionAcceptance(before)
	current, _ := descriptionAcceptance(after)
	for _, item := range old {
		if !slices.Contains(current, item) {
			return ErrHumanOnly.WithMsg("只有人可以删除或修改描述中的验收断言")
		}
	}
	return nil
}

// Prepare only description-managed definitions; structured/manual assertions
// remain unchanged. Removal is an append-only tombstone, not evidence deletion.
func (u *unit) syncDescriptionAcceptance(ctx context.Context, actor Actor, card *Card) error {
	desired, _ := descriptionAcceptance(card.Description)
	comments, err := u.comment.ListByCard(ctx, card.ID)
	if err != nil {
		return wrapDB("读取验收项", err)
	}
	state, err := readAcceptanceState(comments)
	if err != nil {
		return err
	}
	// Keep legacy cards usable if explicit descriptions contain more than
	// the bounded matrix capacity. The read side reports unprepared items.
	limit := max(0, maxAcceptanceCriteria-len(state.manual))
	wanted := make([]AcceptanceCriterion, 0, min(limit, len(desired)))
	add := func(item AcceptanceCriterion) {
		if len(wanted) == limit || slices.Contains(wanted, item) ||
			slices.ContainsFunc(state.manual, func(existing AcceptanceCriterion) bool {
				return existing.Assertion == item.Assertion || existing.ID == item.ID
			}) {
			return
		}
		wanted = append(wanted, item)
	}
	// Prioritize unchanged prepared assertions, even if a larger section
	// was reordered around the matrix capacity limit.
	for _, item := range state.derived {
		if slices.Contains(desired, item) {
			add(item)
		}
	}
	for _, item := range desired {
		add(item)
	}
	for _, old := range state.derived {
		if !slices.Contains(wanted, old) {
			if _, err := u.appendAcceptance(ctx, actor, card, acceptanceEvent{RetiredDescriptionCriterion: old.ID}); err != nil {
				return err
			}
		}
	}
	for _, item := range wanted {
		if !slices.Contains(state.derived, item) {
			if _, err := u.appendAcceptance(ctx, actor, card, acceptanceEvent{DescriptionCriterion: &item}); err != nil {
				return err
			}
		}
	}
	return nil
}
