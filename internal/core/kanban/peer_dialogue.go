package kanban

import (
	"context"
	"encoding/json"
	"strings"
)

// PeerDialogue is trusted desktop-only coordination; it never authorizes delivery.
// A question is its comment ID. No model-provided identifier can close another question.
type PeerDialogue struct {
	Kind       string `json:"kind"`
	Head       string `json:"head"`
	QuestionID int64  `json:"question_id,omitempty"`
	Text       string `json:"text"`
}

const MaxPeerQuestions = 2

type peerDialogueMeta struct {
	Peer *PeerDialogue `json:"peer_dialogue,omitempty"`
}

func PeerQuestion(comments []*Comment) (pending *PeerDialogue, count int) {
	for _, c := range comments {
		var m peerDialogueMeta
		if c.AuthorKind != string(ActorAgent) || json.Unmarshal([]byte(c.Ext), &m) != nil || m.Peer == nil || !fullCommit.MatchString(m.Peer.Head) {
			continue
		}
		p := *m.Peer
		switch p.Kind {
		case "ask":
			count++
			p.QuestionID = c.ID
			pending = &p
		case "answer", "repair":
			if pending != nil && p.QuestionID == pending.QuestionID {
				pending = nil
			}
		}
	}
	return
}
func (u *unit) recordPeerDialogue(ctx context.Context, actor Actor, card *Card, comments []*Comment, p PeerDialogue) error {
	if !actor.IsAgent() || !claimActive(card, u.now()) || card.ClaimedBy != actor.Name {
		return ErrNotHolder
	}
	role, err := acceptanceRole(ctx, u, card)
	if err != nil {
		return err
	}
	p.Text = strings.TrimSpace(p.Text)
	if !fullCommit.MatchString(p.Head) || len(p.Text) == 0 || len(p.Text) > 2000 || strings.Contains(p.Text, testPrefix) || strings.Contains(p.Text, "<!-- slate-") || strings.Contains(p.Text, "slate-upload:") {
		return invalidf("同行澄清必须对应完整候选 SHA 和简短问题/答复")
	}
	pending, n := PeerQuestion(comments)
	label := "独立审查向研发提问："
	switch p.Kind {
	case "ask":
		if role != EngineerReview || pending != nil || n >= MaxPeerQuestions || p.QuestionID != 0 {
			return invalidf("同行提问阶段或预算无效")
		}
	case "answer", "repair":
		if role != EngineerDev || pending == nil || p.QuestionID != pending.QuestionID || (p.Kind == "answer" && p.Head != pending.Head) || (p.Kind == "repair" && p.Head == pending.Head) {
			return invalidf("同行答复阶段、问题或候选版本不匹配")
		}
		label = "研发回答独立审查："
	default:
		return ErrInvalidInput
	}
	raw, err := json.Marshal(peerDialogueMeta{Peer: &p})
	if err != nil {
		return err
	}
	_, _, err = u.addComment(ctx, actor, card, label+p.Text, string(raw))
	return err
}
