package kanban

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"uuid"
)

// This is an independent, per-card clarification lease. It never occupies a
// recruited seat or creates a normal ClaimEngineerID. Only trusted desktop
// code can enter these methods; there is no REST/MCP method for a model.
type PeerLaneParticipant struct {
	SeatID int64  `json:"seat_id"`
	RoleID int64  `json:"role_id"`
	Host   string `json:"host"`
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}
type PeerLaneOrigin struct {
	Developer PeerLaneParticipant `json:"developer"`
	Reviewer  PeerLaneParticipant `json:"reviewer"`
}

func (p PeerLaneParticipant) valid() bool {
	return p.SeatID > 0 && p.Host == "codex" && strings.TrimSpace(p.Model) != "" && len(p.Model) <= 256 && len(p.Effort) <= 32
}
func (o PeerLaneOrigin) valid() bool {
	return o.Developer.valid() && o.Reviewer.valid() && o.Developer.SeatID != o.Reviewer.SeatID
}
func (o PeerLaneOrigin) matches(team []*Engineer, bound int64) bool {
	dev := slices.IndexFunc(team, func(e *Engineer) bool {
		return e.ID == o.Developer.SeatID && e.RoleID == o.Developer.RoleID && stageOf(e.Kind) == EngineerDev
	})
	rev := slices.IndexFunc(team, func(e *Engineer) bool {
		return e.ID == o.Reviewer.SeatID && e.RoleID == o.Reviewer.RoleID && stageOf(e.Kind) == EngineerReview
	})
	return dev >= 0 && rev >= 0 && dispatchBindingMatches(bound, team[dev], team)
}
func (o PeerLaneOrigin) participant(phase string) PeerLaneParticipant {
	if phase == EngineerReview {
		return o.Reviewer
	}
	return o.Developer
}

type PeerLaneState struct {
	Phase        string         `json:"phase"`
	QuestionID   int64          `json:"question_id"`
	Head         string         `json:"head"`
	Origin       PeerLaneOrigin `json:"origin"`
	Owner        string         `json:"owner,omitempty"`
	StartedAtMS  int64          `json:"started_at_ms,omitempty"`
	LeaseUntilMS int64          `json:"lease_until_ms,omitempty"`
	Attempts     int            `json:"attempts,omitempty"`
	RetryAtMS    int64          `json:"retry_at_ms,omitempty"`
	Blocked      string         `json:"blocked,omitempty"`
	Cancelled    bool           `json:"cancelled,omitempty"`
}

const PeerLaneMaxAttempts = 3
const PeerLaneLease = 2 * time.Minute

func (p *PeerLaneState) Ready(now time.Time) bool {
	return p != nil && !p.Cancelled && p.Blocked == "" && p.Attempts < PeerLaneMaxAttempts && p.LeaseUntilMS <= now.UnixMilli() && p.RetryAtMS <= now.UnixMilli()
}

func (p *PeerLaneState) Active(now time.Time) bool {
	return p != nil && p.Owner != "" && p.LeaseUntilMS > now.UnixMilli()
}

type PeerLaneFence struct {
	Version    int64
	QuestionID int64
	Head       string
	Phase      string
	Owner      string
}

func NewPeerLaneFence(card *CardDetail) PeerLaneFence {
	if card == nil || card.PeerLane == nil {
		return PeerLaneFence{}
	}
	p := card.PeerLane
	return PeerLaneFence{Version: card.Version, QuestionID: p.QuestionID, Head: p.Head, Phase: p.Phase, Owner: p.Owner}
}
func (f PeerLaneFence) matches(card *Card) bool {
	p := card.PeerLane
	return p != nil && f.Version == card.Version && f.QuestionID == p.QuestionID && f.Head == p.Head && f.Phase == p.Phase && f.Owner == p.Owner
}

var peerLaneActor = Actor{Kind: ActorSystem, Name: "scheduler-peer"}

func (u *unit) peerLaneRole(ctx context.Context, card *Card) (*Engineer, *Column, []*Column, error) {
	p := card.PeerLane
	if p == nil || !p.Origin.valid() {
		return nil, nil, nil, ErrInvalidInput
	}
	ix, e := u.claimIndex(ctx, card)
	if e != nil {
		return nil, nil, nil, e
	}
	col := ix.columns[card.ColumnID]
	if col == nil || col.IsDone || automaticClaimRole(col, ix.cols) != p.Phase {
		return nil, nil, nil, ErrCardVersionConflict
	}
	probe := *card
	probe.PeerLane = nil
	if e := checkClaimGate(&probe, col.HumanGate); e != nil {
		return nil, nil, nil, e
	}
	if len(unfinishedDeps(card, ix.cards, ix.doneCols)) > 0 {
		return nil, nil, nil, ErrCardWaiting
	}
	if claimActive(card, ix.now) {
		return nil, nil, nil, ErrCardClaimed
	}
	team, e := u.engineer.ListByBoard(ctx, card.BoardID)
	if e != nil {
		return nil, nil, nil, e
	}
	if !p.Origin.matches(team, card.EngineerID) {
		return nil, nil, nil, ErrNotHolder
	}
	id := p.Origin.participant(p.Phase).SeatID
	for _, seat := range team {
		if seat.ID == id {
			return seat, col, ix.cols, nil
		}
	}
	return nil, nil, nil, ErrNotHolder
}

// Peer work is actual engineering time, but never part of the ordinary
// seat occupancy count. Accumulate its independent lease into the same
// per-card engineer duration ledger exactly once.
func (u *unit) closePeerLaneLease(ctx context.Context, card *Card) error {
	p := card.PeerLane
	if p == nil || p.Owner == "" || p.StartedAtMS == 0 || p.LeaseUntilMS == 0 {
		return nil
	}
	if e := u.ensureLeaseUsage(ctx, card); e != nil {
		return e
	}
	id := p.Origin.participant(p.Phase).SeatID
	card.LeaseUsage.add(id, time.UnixMilli(p.StartedAtMS), minTime(u.now(), time.UnixMilli(p.LeaseUntilMS)))
	p.StartedAtMS = 0
	return nil
}

func (c Core) ClaimPeerLane(ctx context.Context, id int64, f PeerLaneFence, owner string) (*CardDetail, error) {
	if _, e := uuid.Parse(owner); e != nil {
		return nil, ErrInvalidInput
	}
	board, e := c.boardOfCard(ctx, id)
	if e != nil {
		return nil, e
	}
	e = c.run(ctx, board, func(u *unit) error {
		card, e := u.loadCard(ctx, board, id)
		if e != nil {
			return e
		}
		if !f.matches(card) || !card.PeerLane.Ready(u.now()) {
			return ErrCardClaimed
		}
		seat, _, _, e := u.peerLaneRole(ctx, card)
		if e != nil {
			return e
		}
		if e = u.closePeerLaneLease(ctx, card); e != nil {
			return e
		}
		if e = u.ensureLeaseUsage(ctx, card); e != nil {
			return e
		}
		card.LeaseUsage.rememberName(seat.ID, seat.Name)
		p := card.PeerLane
		p.Owner = owner
		p.StartedAtMS = u.now().UnixMilli()
		p.LeaseUntilMS = u.now().Add(PeerLaneLease).UnixMilli()
		p.Attempts++
		p.RetryAtMS = 0
		return u.saveCardChange(ctx, peerLaneActor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}})
	})
	if e != nil {
		return nil, e
	}
	return c.GetCardDetail(ctx, id)
}

func (u *unit) peerLaneComment(ctx context.Context, card *Card, actor Actor, p PeerDialogue) (int64, error) {
	if !fullCommit.MatchString(p.Head) || strings.TrimSpace(p.Text) == "" || len(p.Text) > 2000 || strings.Contains(p.Text, testPrefix) || strings.Contains(p.Text, "<!-- slate-") || strings.Contains(p.Text, "slate-upload:") {
		return 0, ErrInvalidInput
	}
	raw, e := json.Marshal(peerDialogueMeta{Peer: &p})
	if e != nil {
		return 0, e
	}
	label := "研发回答独立审查："
	if p.Kind == "ask" {
		label = "独立审查向研发提问："
	}
	comment, _, e := u.addComment(ctx, actor, card, label+p.Text, string(raw))
	if e != nil {
		return 0, e
	}
	return comment.ID, nil
}
func (u *unit) movePeerLane(ctx context.Context, card *Card, actor Actor, from, to *Column, reason string) error {
	if to == nil || from == nil || to.IsDone || to.ID == from.ID {
		return ErrInvalidInput
	}
	if e := u.checkHumanTransition(ctx, actor, card, from, to); e != nil {
		return e
	}
	others, e := u.cardsExcept(ctx, to.ID, card.ID)
	if e != nil {
		return e
	}
	pos, _, e := u.placeCard(ctx, others, topRef(others, true, 0, 0), 0)
	if e != nil {
		return e
	}
	card.ColumnID, card.Position = to.ID, pos
	return u.commitMove(ctx, actor, card, from, to, MoveCardInput{ReturnReason: reason})
}

// CompletePeerLane accepts only the current leased question and unchanged
// candidate. No code delivery, test receipt, approval or merge is available.
func (c Core) CompletePeerLane(ctx context.Context, id int64, f PeerLaneFence, digest, outcome, text string) (*CardDetail, error) {
	board, e := c.boardOfCard(ctx, id)
	if e != nil {
		return nil, e
	}
	e = c.run(ctx, board, func(u *unit) error {
		card, e := u.loadCard(ctx, board, id)
		if e != nil {
			return e
		}
		if !f.matches(card) || f.Owner == "" || card.PeerLane.LeaseUntilMS <= u.now().UnixMilli() {
			return ErrNotHolder
		}
		seat, from, cols, e := u.peerLaneRole(ctx, card)
		if e != nil {
			return e
		}
		actor := Actor{Kind: ActorAgent, Name: seat.Name}
		comments, e := u.comment.ListByCard(ctx, id)
		if e != nil {
			return e
		}
		if digest == "" || DispatchFeedbackDigest(comments, actor.Name) != digest {
			return ErrCardVersionConflict
		}
		if strings.TrimSpace(text) == "" || len(text) > 2000 || strings.Contains(text, testPrefix) || strings.Contains(text, "<!-- slate-") || strings.Contains(text, "slate-upload:") {
			return ErrInvalidInput
		}
		if e = u.closePeerLaneLease(ctx, card); e != nil {
			return e
		}
		p := card.PeerLane
		pending, n := PeerQuestion(comments)
		origin, head, q := p.Origin, p.Head, p.QuestionID
		switch p.Phase {
		case EngineerDev:
			if pending == nil || pending.QuestionID != q || pending.Head != head {
				return ErrCardVersionConflict
			}
			if outcome != "answer_peer" && outcome != "needs_work" {
				return ErrInvalidInput
			}
			if outcome == "answer_peer" {
				ids, e := PendingReworkIDs(comments)
				if e != nil {
					return e
				}
				if len(ids) > 0 || len(DecisionHistory(comments)) > 0 {
					return ErrCardVersionConflict
				}
			} else {
				text = "需进入普通研发流程处理：" + text
			}
			if _, e = u.peerLaneComment(ctx, card, actor, PeerDialogue{Kind: "answer", Head: head, QuestionID: q, Text: text}); e != nil {
				return e
			}
			if outcome == "needs_work" {
				card.PeerLane = nil
				return u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}})
			}
			to := columnByID(cols, from.NextColumnID)
			if to == nil || !developmentToReview(from, to) {
				return ErrInvalidInput
			}
			card.PeerLane = &PeerLaneState{Phase: EngineerReview, Head: head, QuestionID: q, Origin: origin}
			return u.movePeerLane(ctx, card, actor, from, to, "")
		case EngineerReview:
			if pending != nil {
				return ErrCardVersionConflict
			}
			if outcome == "continue_review" {
				if _, _, e = u.addComment(ctx, actor, card, "同行澄清结束，等待正常独立审查："+text, ""); e != nil {
					return e
				}
				card.PeerLane = nil
				return u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}})
			}
			if outcome != "ask_peer" || n >= MaxPeerQuestions {
				return ErrInvalidInput
			}
			var to *Column
			for _, col := range cols {
				if developmentToReview(col, from) {
					to = col
					break
				}
			}
			if to == nil {
				return ErrInvalidInput
			}
			newQuestion, e := u.peerLaneComment(ctx, card, actor, PeerDialogue{Kind: "ask", Head: head, Text: text})
			if e != nil {
				return e
			}
			card.PeerLane = &PeerLaneState{Phase: EngineerDev, Head: head, QuestionID: newQuestion, Origin: origin}
			return u.movePeerLane(ctx, card, actor, from, to, "clarification")
		default:
			return ErrInvalidInput
		}
	})
	if e != nil {
		return nil, e
	}
	return c.GetCardDetail(ctx, id)
}

func peerLaneProblem(problem string) string {
	problem = strings.ReplaceAll(problem, testPrefix, "[test text]")
	problem = strings.ReplaceAll(problem, "<!-- slate-", "[internal marker]")
	problem = strings.ReplaceAll(problem, "slate-upload:", "[upload reference]")
	return truncateRunes(problem, 500)
}

// Release does not apply a staged result. On uncertainty a bounded retry may
// reconcile the old native turn; exhausted attempts park visibly.
func (c Core) ReleasePeerLane(ctx context.Context, id int64, f PeerLaneFence, problem string) error {
	board, e := c.boardOfCard(ctx, id)
	if e != nil {
		return e
	}
	return c.run(ctx, board, func(u *unit) error {
		card, e := u.loadCard(ctx, board, id)
		if e != nil {
			return e
		}
		p := card.PeerLane
		if p == nil || p.Owner == "" || p.Owner != f.Owner || p.QuestionID != f.QuestionID || p.Head != f.Head || p.Phase != f.Phase {
			return ErrNotHolder
		}
		if e = u.closePeerLaneLease(ctx, card); e != nil {
			return e
		}
		if p.Cancelled {
			card.PeerLane = nil
			card.AutoClaimAfter = u.now().Add(5 * time.Minute).UnixMilli()
			return u.saveCardChange(ctx, peerLaneActor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}})
		}
		p.Owner = ""
		p.LeaseUntilMS = 0
		if p.Attempts >= PeerLaneMaxAttempts {
			p.Blocked = peerLaneProblem(problem)
			if p.Blocked == "" {
				p.Blocked = "同行澄清重试耗尽"
			}
			if _, _, e := u.addComment(ctx, peerLaneActor, card, "同行澄清暂停，普通任务席位未占用："+p.Blocked, ""); e != nil {
				return e
			}
		} else {
			p.RetryAtMS = u.now().Add(2 * time.Second).UnixMilli()
		}
		return u.saveCardChange(ctx, peerLaneActor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}})
	})
}

// ParkPeerLane can only mark the exact unowned/expired clarification state.
// It cannot finish a task or revoke an active peer or ordinary lease.
func (c Core) ParkPeerLane(ctx context.Context, id int64, f PeerLaneFence, problem string) error {
	board, e := c.boardOfCard(ctx, id)
	if e != nil {
		return e
	}
	return c.run(ctx, board, func(u *unit) error {
		card, e := u.loadCard(ctx, board, id)
		if e != nil {
			return e
		}
		if !f.matches(card) || card.PeerLane.LeaseUntilMS > u.now().UnixMilli() || claimActive(card, u.now()) {
			return ErrNotHolder
		}
		p := card.PeerLane
		if p.Blocked != "" {
			return nil
		}
		if e = u.closePeerLaneLease(ctx, card); e != nil {
			return e
		}
		if p.Cancelled {
			card.PeerLane = nil
			card.AutoClaimAfter = u.now().Add(5 * time.Minute).UnixMilli()
			return u.saveCardChange(ctx, peerLaneActor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}})
		}
		p.Owner = ""
		p.LeaseUntilMS = 0
		p.Blocked = peerLaneProblem(problem)
		if p.Blocked == "" {
			p.Blocked = "同行澄清需要核对"
		}
		if _, _, e = u.addComment(ctx, peerLaneActor, card, "同行澄清暂停，普通席位未占用："+p.Blocked, ""); e != nil {
			return e
		}
		return u.saveCardChange(ctx, peerLaneActor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}})
	})
}
