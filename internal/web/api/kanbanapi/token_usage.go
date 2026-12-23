package kanbanapi

import (
	"context"

	"slate-kanban/internal/core/kanban"
)

type tokenUsageInput struct {
	BoardID int64  `form:"board_id"`
	CardID  int64  `form:"card_id"`
	From    string `form:"from"`
	To      string `form:"to"`
	All     int    `form:"all"`
}

func (a API) tokenUsage(ctx context.Context, actor kanban.Actor, in *tokenUsageInput) (*kanban.TokenUsageSummary, error) {
	return a.core.TokenUsageSummary(ctx, actor, kanban.TokenUsageFilter{BoardID: in.BoardID, CardID: in.CardID, From: in.From, To: in.To, All: in.All == 1})
}
