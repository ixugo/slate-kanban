package kanban

import (
	"context"
	"slices"
	"strings"
)

type PreparationHit struct {
	ColumnID        int64    `json:"-"`
	Done            bool     `json:"done"`
	ID              int64    `json:"id"`
	Key             string   `json:"key"`
	Title           string   `json:"title"`
	Description     string   `json:"description"`
	WaitsOn         []int64  `json:"waits_on,omitempty" gorm:"serializer:json"`
	Column          string   `json:"column,omitempty" gorm:"-"`
	MatchedKeywords []string `json:"matched_keywords,omitempty" gorm:"-"`
	SummaryLimited  bool     `json:"summary_limited,omitempty" gorm:"-"`
}

type DispatchPreparation struct {
	Keywords     []string
	WaitsOn      []int64
	Tags         []string
	ReviewSearch bool
}

// Dispatch-only capability. Never expose arbitrary UpdateCardInput to the model.
func (c Core) PrepareDispatch(ctx context.Context, actor Actor, expected *CardDetail, in DispatchPreparation) (*Card, []PreparationHit, error) {
	if err := requireAgent(actor); err != nil {
		return nil, nil, err
	}
	words, deps, tags := in.Keywords, in.WaitsOn, in.Tags
	var saved *Card
	var hits []PreparationHit
	err := c.run(ctx, expected.BoardID, func(u *unit) error {
		card, err := u.loadCard(ctx, expected.BoardID, expected.ID)
		if err != nil {
			return err
		}
		if err = u.checkCardWritable(actor, card); err != nil {
			return err
		}
		if card.ClaimEngineerID != expected.ClaimEngineerID || card.Version != expected.Version || card.ColumnID != expected.ColumnID {
			return ErrCardVersionConflict
		}
		comments, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(comments, expected.Comments, func(a, b *Comment) bool { return a.ID == b.ID && a.Body == b.Body }) {
			return ErrCardVersionConflict
		}
		saved = card
		if words != nil {
			if (len(card.WaitsOn) > 0 && !in.ReviewSearch) || len(words) == 0 || len(words) > 8 {
				return ErrInvalidInput
			}
			for i, w := range words {
				words[i] = strings.TrimSpace(w)
				if words[i] == "" || len(words[i]) > 128 {
					return ErrInvalidInput
				}
			}
			hits, err = u.card.SearchPreparation(ctx, card.BoardID, card.ID, words)
			if err != nil {
				return err
			}
			cols, err := u.column.ListByBoard(ctx, card.BoardID)
			if err != nil {
				return err
			}
			for i := range hits {
				if col := columnByID(cols, hits[i].ColumnID); col != nil {
					hits[i].Done = col.IsDone
					if !in.ReviewSearch && !col.IsDone {
						hits[i].Column = col.Name
					}
				}
				if in.ReviewSearch {
					// Preserve formal review's previous result shape and prefix.
					hits[i].WaitsOn = nil
					if r := []rune(hits[i].Description); len(r) > 800 {
						hits[i].Description = string(r[:800]) + "…"
					}
				} else {
					projectPreparationHit(&hits[i], words)
				}
			}
			return err
		}
		var patch UpdateCardInput
		if len(deps) > 0 {
			if len(card.WaitsOn) > 0 {
				return ErrInvalidInput
			}
			patch.WaitsOn = &deps
		}
		if len(tags) > 0 {
			if len(card.TagIDs) > 0 {
				return ErrInvalidInput
			}
			ids, _, err := u.resolveTagNames(ctx, card.BoardID, tags, false)
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				return ErrInvalidInput
			}
			patch.TagIDs = &ids
		}
		return u.updateCard(ctx, actor, card, patch)
	})
	return saved, hits, err
}
