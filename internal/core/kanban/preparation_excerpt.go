package kanban

import (
	"slices"
	"strings"
	"unicode"
)

// preparationExcerpt is a deterministic evidence projection, not an AI
// summary: retain an introductory excerpt plus literal match neighborhoods.
// Keep every returned candidate; ambiguous relations should be omitted, not
// inferred from keywords alone. Formal review retains the prior 800-rune view.
const preparationExcerptBudget = 420

type preparationRange struct{ start, end int }

func lowerRunes(s string) []rune {
	r := []rune(s)
	for i, c := range r {
		r[i] = unicode.ToLower(c)
	}
	return r
}
func firstRuneMatch(haystack, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return -1
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		if slices.Equal(haystack[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}

func projectPreparationHit(hit *PreparationHit, words []string) {
	raw := []rune(hit.Description)
	if len(raw) <= preparationExcerptBudget {
		return
	} // literal evidence is already visible in full
	lower := lowerRunes(hit.Description)
	title := lowerRunes(hit.Title)
	budget := preparationExcerptBudget
	prefix := min(len(raw), 120)
	ranges := []preparationRange{{0, prefix}}
	// Collect a literal keyword match even when it occurs beyond the old
	// 800-rune prefix. A bounded neighborhood makes the match inspectable.
	var matches []preparationRange
	for _, word := range words {
		needle := lowerRunes(word)
		at := firstRuneMatch(lower, needle)
		if at < 0 && firstRuneMatch(title, needle) < 0 {
			continue
		}
		if !slices.Contains(hit.MatchedKeywords, word) {
			hit.MatchedKeywords = append(hit.MatchedKeywords, word)
		}
		if at < 0 || at+len(needle) <= prefix {
			continue
		}
		matches = append(matches, preparationRange{at, at + len(needle)})
	}
	remaining := budget - prefix
	// First occurrence of each keyword has surrounding context when it
	// fits. If there is insufficient budget, the explicit match list still
	// records literal matches; no inferred relation is supplied.
	for i, m := range matches {
		available := remaining / (len(matches) - i)
		if available < m.end-m.start {
			continue
		}
		margin := min(36, (available-(m.end-m.start))/2)
		start, end := max(0, m.start-margin), min(len(raw), m.end+margin)
		ranges = append(ranges, preparationRange{start, end})
		remaining -= end - start
	}
	if remaining > 0 {
		// No far match: retain more opening text instead of padding context.
		ranges[0].end = min(len(raw), prefix+remaining)
	}
	slices.SortFunc(ranges, func(a, b preparationRange) int { return a.start - b.start })
	merged := []preparationRange{ranges[0]}
	for _, r := range ranges[1:] {
		last := &merged[len(merged)-1]
		if r.start <= last.end {
			last.end = max(last.end, r.end)
		} else {
			merged = append(merged, r)
		}
	}
	var b strings.Builder
	for i, r := range merged {
		if i > 0 {
			b.WriteString(" … ")
		}
		b.WriteString(string(raw[r.start:r.end]))
	}
	if merged[len(merged)-1].end < len(raw) {
		b.WriteString(" …")
	}
	hit.Description = b.String()
	hit.SummaryLimited = true
}
