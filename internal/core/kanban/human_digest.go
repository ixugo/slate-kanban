package kanban

import (
	"crypto/sha256"
	"fmt"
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
