package kanban

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// HumanDigest fences additions and deletions independently of card.Version.
func HumanDigest(comments []*Comment) string {
	h := sha256.New()
	for _, c := range comments {
		if c.AuthorKind == string(ActorHuman) {
			fmt.Fprintf(h, "%d:%d:%s", c.ID, len(c.Body), c.Body)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:16])
}

// DispatchFeedbackDigest fences meaningful instructions from other agents as
// well as human comments for desktop formal execution. Approval HumanDigest
// remains a distinct human-only contract.
func DispatchFeedbackDigest(comments []*Comment, worker string) string {
	h := sha256.New()
	for _, c := range comments {
		if c.AuthorKind == string(ActorHuman) ||
			(c.AuthorKind == string(ActorAgent) && c.Author != "" && c.Author != worker && strings.TrimSpace(c.Body) != "") {
			fmt.Fprintf(h, "%d:%d:%s", c.ID, len(c.Body), c.Body)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:16])
}
