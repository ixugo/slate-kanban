package kanban_test

import (
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func TestDualPeerDialogueFencesAndBudget(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	team := e.setEngineers(t, []member{{Name: "dev", Kind: kanban.EngineerDev, Prompt: "开发"}, {Name: "review", Kind: kanban.EngineerReview, Prompt: "测试"}})
	card := e.card(t, colDoing, "测试双会话")
	dev := kanban.Actor{Kind: kanban.ActorAgent, Name: "dev"}
	rev := kanban.Actor{Kind: kanban.ActorAgent, Name: "rev"}
	head := strings.Repeat("a", 40)
	claim := func(a kanban.Actor, seat int64) *kanban.CardDetail {
		t.Helper()
		d, err := e.core.ClaimCard(ctx, a, card.ID, kanban.ClaimCardInput{EngineerID: seat})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	move := func(a kanban.Actor, d *kanban.CardDetail, p *kanban.PeerDialogue, col int, reason string) error {
		t.Helper()
		_, err := e.core.MoveCard(ctx, a, card.ID, kanban.MoveCardInput{ColumnID: e.col(col), ExpectedVersion: &d.Version, DispatchFeedbackDigest: kanban.DispatchFeedbackDigest(d.Comments, a.Name), ReturnReason: reason, Peer: p})
		return err
	}
	d := claim(dev, team[0].ID)
	if err := move(dev, d, &kanban.PeerDialogue{Kind: "ask", Head: head, Text: "wrong role"}, colReview, "clarification"); err == nil {
		t.Fatal("developer forged question")
	}
	if _, err := e.core.FinishCard(ctx, dev, card.ID, kanban.FinishCardInput{ColumnID: e.col(colReview), Summary: "已验证候选"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < kanban.MaxPeerQuestions; i++ {
		r := claim(rev, team[1].ID)
		ask := &kanban.PeerDialogue{Kind: "ask", Head: head, Text: "请解释具体边界"}
		if err := move(rev, r, nil, colDoing, "clarification"); err == nil {
			t.Fatal("public return classification permitted")
		}
		if err := move(rev, r, ask, colDoing, "clarification"); err != nil {
			t.Fatal(err)
		}
		if err := move(rev, r, ask, colDoing, "clarification"); err == nil {
			t.Fatal("duplicate stale request accepted")
		}
		d := claim(dev, team[0].ID)
		p, n := kanban.PeerQuestion(d.Comments)
		if p == nil || n != i+1 {
			t.Fatalf("pending/count %v %d", p, n)
		}
		ans := &kanban.PeerDialogue{Kind: "answer", Head: strings.Repeat("b", 40), QuestionID: p.QuestionID, Text: "候选解释"}
		if err := move(dev, d, ans, colReview, ""); err == nil {
			t.Fatal("wrong candidate accepted")
		}
		ans.Head = head
		ans.QuestionID++
		if err := move(dev, d, ans, colReview, ""); err == nil {
			t.Fatal("wrong question accepted")
		}
		ans.QuestionID = p.QuestionID
		if err := move(dev, d, ans, colReview, ""); err != nil {
			t.Fatal(err)
		}
	}
	r := claim(rev, team[1].ID)
	if p, n := kanban.PeerQuestion(r.Comments); p != nil || n != kanban.MaxPeerQuestions {
		t.Fatalf("question state %v %d", p, n)
	}
	if err := move(rev, r, &kanban.PeerDialogue{Kind: "ask", Head: head, Text: "超限"}, colDoing, "clarification"); err == nil {
		t.Fatal("budget bypassed")
	}
	if returns, err := e.core.ReviewReturns(ctx, e.board.ID); err != nil || len(returns) != 0 {
		t.Fatalf("peer clarification counted as review failure %v %v", returns, err)
	}
}
