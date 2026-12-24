package kanban

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"strings"
	"time"
)

// AddFencedReviewApproval records an approval, never a merge, with the same
// screenshot guard as AddReviewComment and exact snapshot/holder fencing.
func (c Core) AddFencedReviewApproval(ctx context.Context, actor Actor, cardID int64, body string, version, engineerID int64, feedback, base, head string, trustedLocal bool) (*CommentWriteResult, error) {
	if err := requireAgent(actor); err != nil {
		return nil, err
	}
	if version <= 0 || feedback == "" || !fullCommit.MatchString(base) || !fullCommit.MatchString(head) || base == head || !reviewLine.MatchString(reworkText(body)) || !strings.HasSuffix(strings.TrimSpace(body), "Slate review: "+base[:6]+".."+head[:6]) {
		return nil, ErrInvalidInput
	}
	if err := checkText("审查证据", body, 1, maxCommentLen); err != nil {
		return nil, err
	}
	boardID, err := c.boardOfCard(ctx, cardID)
	if err != nil {
		return nil, err
	}
	var out CommentWriteResult
	err = c.run(ctx, boardID, func(u *unit) error {
		card, err := u.loadCard(ctx, boardID, cardID)
		if err != nil {
			return err
		}
		if err := checkCardUnarchived(card); err != nil {
			return err
		}
		if card.ReviewLoopBlocked() || !claimActive(card, u.now()) || card.ClaimedBy != actor.Name || card.ClaimEngineerID != engineerID {
			return ErrNotHolder
		}
		if card.Version != version {
			return ErrCardVersionConflict
		}
		from, to, err := u.finishTarget(ctx, card, 0)
		if err != nil {
			return err
		}
		if from.IsDone || !to.IsDone || card.PendingAcceptance {
			return ErrInvalidInput
		}
		engineers, err := u.engineer.ListByBoard(ctx, boardID)
		if err != nil {
			return err
		}
		if len(engineers) > 0 {
			valid := false
			for _, engineer := range engineers {
				if engineer.ID == engineerID && engineer.Kind == EngineerReview {
					valid = true
					break
				}
			}
			if !valid {
				return ErrNotHolder
			}
		}
		comments, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return err
		}
		if DispatchFeedbackDigest(comments, actor.Name) != feedback {
			return ErrCardVersionConflict
		}
		if err := u.checkAcceptanceApproval(ctx, card, comments, head); err != nil {
			return err
		}
		cols, err := u.column.ListByBoard(ctx, boardID)
		if err != nil {
			return err
		}
		tags, err := u.tag.ListByBoard(ctx, boardID)
		if err != nil {
			return err
		}
		deps, err := loadDependencies(ctx, u.card, card)
		if err != nil {
			return err
		}
		ix := newBoardIndex(u.now(), time.Local, cols, tags, append([]*Card{card}, deps...))
		detail := &CardDetail{CardView: ix.view(card), Comments: comments, ColumnInstruction: from.Instruction, Dependencies: dependencyRefs(ix, deps)}
		if detail.Waiting {
			return ErrInvalidInput.WithMsg("任务依赖尚未完成")
		}
		ext := ""
		if trustedLocal {
			// Only an internal local Git verification can make an approval resumable
			// by desktop without a fresh independent review. Never trust MCP prose.
			raw, err := json.Marshal(map[string]string{"desktop_marker": "<!-- slate-desktop:review-approved -->", "proof": ReviewApprovalProof(detail, base, head), "dispatch_feedback": ReviewApprovalFeedback(detail, actor.Name)})
			if err != nil {
				return err
			}
			ext = string(raw)
		}
		ext, err = u.checkScreenshots(ctx, card, comments, shotReport{body: body, ext: ext, approval: true})
		if err != nil {
			return err
		}
		if err := u.saveRenewedLease(ctx, actor, card); err != nil {
			return err
		}
		out.LeaseExpires = card.ClaimExpiresAt
		out.Comment, out.EventSeq, err = u.addComment(ctx, actor, card, body, ext)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ReviewApprovalProof links approval to the exact reviewed range, card
// requirements and feedback snapshot. Both native and guardian paths use it.
func ReviewApprovalProof(c *CardDetail, base, head string) string {
	fields := []any{c.Title, c.Description, c.Tags, c.ColumnInstruction, c.Dependencies, HumanDigest(c.Comments), c.Branch, c.TargetBranch, c.BaseSHA, c.Iteration, base, head}
	if c.EvidenceType != "" && c.EvidenceType != "auto" {
		fields = append(fields, c.EvidenceType)
	}
	raw, _ := json.Marshal(fields)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func ReviewApprovalFeedback(c *CardDetail, reviewer string) string {
	var meaningful []*Comment
	for _, comment := range c.Comments {
		var meta struct {
			Marker string `json:"desktop_marker"`
		}
		if comment.Ext == "" {
			_, meta.Marker, _ = strings.CutLast(comment.Body, "\n")
		} else {
			_ = json.Unmarshal([]byte(comment.Ext), &meta)
		}
		if meta.Marker == "<!-- slate-desktop:merge-blocked -->" {
			continue
		}
		meaningful = append(meaningful, comment)
	}
	return DispatchFeedbackDigest(meaningful, reviewer)
}
