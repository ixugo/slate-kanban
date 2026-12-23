package kanban

import (
	"context"
	"slices"
	"strings"
)

type ReviewPrerequisite struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}
type ReviewDeferral struct {
	Reason   string               `json:"reason"`
	Resume   string               `json:"resume"`
	Existing []int64              `json:"existing_ids,omitempty"`
	Create   []ReviewPrerequisite `json:"create,omitempty"`
}

// DeferReview never accepts a target column or an approval from the caller.
// The desktop supplies the linked workflow stages from its verified template.
func (c Core) DeferReview(ctx context.Context, actor Actor, expected *CardDetail, inboxID, todoID, devID int64, in ReviewDeferral) ([]string, error) {
	if err := requireAgent(actor); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Resume != "development" && in.Resume != "review" || in.Reason == "" || reviewLine.MatchString(reworkText(in.Reason)) || len(in.Create) > maxWaitsOn || len(in.Existing) > maxWaitsOn {
		return nil, ErrInvalidInput
	}
	var keys []string
	err := c.run(ctx, expected.BoardID, func(u *unit) error {
		card, err := u.loadCard(ctx, expected.BoardID, expected.ID)
		if err != nil {
			return err
		}
		if err = u.checkCardWritable(actor, card); err != nil {
			return err
		}
		if card.Version != expected.Version || card.ColumnID != expected.ColumnID || card.ClaimEngineerID != expected.ClaimEngineerID || card.PendingAcceptance || card.HumanOnly {
			return ErrCardVersionConflict
		}
		comments, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(comments, expected.Comments, func(a, b *Comment) bool { return a.ID == b.ID && a.Body == b.Body }) {
			return ErrCardVersionConflict
		}
		cols, err := u.column.ListByBoard(ctx, card.BoardID)
		if err != nil {
			return err
		}
		todo, dev, review := columnByID(cols, todoID), columnByID(cols, devID), columnByID(cols, card.ColumnID)
		if todo == nil || dev == nil || review == nil || todo.IsDone || dev.IsDone || todo.HumanGate || dev.HumanGate || review.HumanGate || todo.NextColumnID != dev.ID || dev.NextColumnID != review.ID || review.Instruction != expected.ColumnInstruction {
			return ErrInvalidInput
		}
		move := MoveCardInput{ColumnID: dev.ID, ReturnReason: "other"}
		if err = u.validateReturn(ctx, actor, card, review, dev, move); err != nil {
			return err
		}
		all, err := u.card.ListByBoard(ctx, card.BoardID)
		if err != nil {
			return err
		}
		byID := map[int64]*Card{}
		byTitle := map[string]*Card{}
		for _, other := range all {
			if other.ArchivedAt != nil {
				continue
			}
			byID[other.ID] = other
			key := strings.ToLower(strings.TrimSpace(other.Title))
			if prev := byTitle[key]; prev == nil || other.ID > prev.ID {
				byTitle[key] = other
			}
		}
		ids := slices.Clone(card.WaitsOn)
		link := func(other *Card) error {
			if other == nil || other.ID == card.ID {
				return ErrInvalidInput
			}
			col := columnByID(cols, other.ColumnID)
			if col == nil || col.IsDone {
				return ErrInvalidInput
			}
			// Reused inbox items would otherwise block their dependent indefinitely.
			// Never reset work already in progress or take over another holder.
			switch col.ID {
			case inboxID:
				if col.NextColumnID != todo.ID || col.HumanGate || other.HumanOnly || claimActive(other, u.now()) {
					return ErrInvalidInput
				}
				if err := u.moveCard(ctx, actor, other, MoveCardInput{ColumnID: todo.ID}); err != nil {
					return err
				}
				if other.ColumnID != todo.ID {
					return ErrInvalidInput
				}
			case todo.ID, dev.ID, review.ID:
			default:
				return ErrInvalidInput
			}
			if !slices.Contains(ids, other.ID) {
				ids = append(ids, other.ID)
				keys = append(keys, other.Key)
			}
			return nil
		}
		for _, id := range in.Existing {
			if err = link(byID[id]); err != nil {
				return err
			}
		}
		for _, item := range in.Create {
			title := strings.TrimSpace(item.Title)
			if title == "" || strings.TrimSpace(item.Description) == "" {
				return ErrInvalidInput
			}
			key := strings.ToLower(title)
			other := byTitle[key]
			if other == nil {
				other, err = u.createCard(ctx, actor, card.BoardID, CreateCardInput{Title: title, Description: item.Description, ColumnID: todo.ID})
				if err != nil {
					return err
				}
				if err = u.fireCreateRules(ctx, actor, other); err != nil {
					return err
				}
				if other.ColumnID != todo.ID {
					return ErrInvalidInput
				}
				byTitle[key] = other
			}
			if err = link(other); err != nil {
				return err
			}
		}
		if len(keys) == 0 {
			return ErrInvalidInput
		}
		if err = u.updateCard(ctx, actor, card, UpdateCardInput{WaitsOn: &ids}); err != nil {
			return err
		}
		body := in.Reason + "\n\n等待前置任务交付 · " + strings.Join(keys, "、")
		if err = checkText("评论内容", body, 1, maxCommentLen); err != nil {
			return err
		}
		if _, _, err = u.addComment(ctx, actor, card, body, `{"desktop_marker":"<!-- slate-desktop:review-deferred -->"}`); err != nil {
			return err
		}
		if in.Resume == "development" {
			if err = u.moveCard(ctx, actor, card, move); err != nil {
				return err
			}
			if card.ColumnID != dev.ID {
				return ErrInvalidInput
			}
		} else {
			_, err = u.releaseCard(ctx, actor, card)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}
