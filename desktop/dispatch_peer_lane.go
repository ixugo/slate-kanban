package desktop

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

type peerLaneCore interface {
	ClaimPeerLane(context.Context, int64, kanban.PeerLaneFence, string) (*kanban.CardDetail, error)
	CompletePeerLane(context.Context, int64, kanban.PeerLaneFence, string, string, string) (*kanban.CardDetail, error)
	ReleasePeerLane(context.Context, int64, kanban.PeerLaneFence, string) error
	ParkPeerLane(context.Context, int64, kanban.PeerLaneFence, string) error
}

func (s dispatchSession) rememberPeerParticipant(job dispatchJob, profile dispatchProfile) error {
	if !s.dualAutomatic {
		return nil
	}
	if profile.Host != "codex" || profile.Model == "" || s.dir == "" {
		return errors.New("missing dual peer origin")
	}
	p := kanban.PeerLaneParticipant{SeatID: job.engineer.ID, RoleID: job.engineer.RoleID, Host: profile.Host, Model: profile.Model, Effort: profile.Effort}
	raw, e := json.Marshal(p)
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(s.dir, ".peer-participant-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	_, e = tmp.Write(raw)
	e = errors.Join(e, tmp.Sync(), tmp.Close())
	if e != nil {
		return e
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, "peer-participant.json"))
}
func (s dispatchSession) peerParticipant() (kanban.PeerLaneParticipant, error) {
	var p kanban.PeerLaneParticipant
	raw, e := os.ReadFile(filepath.Join(s.dir, "peer-participant.json"))
	if e != nil {
		return p, e
	}
	if e = jsonv2.Unmarshal(raw, &p, jsonv2.RejectUnknownMembers(true)); e != nil {
		return p, e
	}
	id, e := s.priorThread()
	if e != nil || id == "" {
		return p, errors.New("peer origin has no persisted native thread")
	}
	if p.SeatID <= 0 || p.Host != "codex" || p.Model == "" {
		return p, errors.New("invalid peer participant")
	}
	return p, nil
}
func (d *dispatchRun) peerOrigin(job dispatchJob, card *kanban.CardDetail, review dispatchSession) (*kanban.PeerLaneOrigin, error) {
	r, e := review.peerParticipant()
	if e != nil {
		return nil, e
	}
	dev := job
	dev.review = false
	s, e := taskDispatchSession(d.sessions, dev, card.Key+"-dual")
	if e != nil {
		return nil, e
	}
	p, e := s.peerParticipant()
	if e != nil {
		return nil, e
	}
	if r.SeatID != job.engineer.ID {
		return nil, errors.New("review origin changed")
	}
	return &kanban.PeerLaneOrigin{Developer: p, Reviewer: r}, nil
}

func peerLaneReceiptSchema(review bool) json.RawMessage {
	outcomes := []string{"answer_peer", "needs_work"}
	if review {
		outcomes = []string{"ask_peer", "continue_review"}
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "required": []string{"summary", "result"}, "properties": map[string]any{"summary": map[string]any{"type": "string", "minLength": 1, "maxLength": 2000}, "result": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"outcome"}, "properties": map[string]any{"outcome": map[string]any{"type": "string", "enum": outcomes}}}}})
	return b
}
func parsePeerLaneReceipt(raw []byte, review bool) (dispatchReply, error) {
	var v struct {
		Summary string `json:"summary"`
		Result  struct {
			Outcome string `json:"outcome"`
		} `json:"result"`
	}
	if e := jsonv2.Unmarshal(raw, &v, jsonv2.RejectUnknownMembers(true)); e != nil {
		return dispatchReply{}, structuredFormat("invalid clarification-only receipt")
	}
	s := strings.TrimSpace(v.Summary)
	if s == "" || len(s) > 2000 || strings.Contains(s, "Slate test:") || strings.Contains(s, "<!-- slate-") || strings.Contains(s, "slate-upload:") {
		return dispatchReply{}, structuredFormat("clarification requires concise factual text, not code or test evidence")
	}
	o := v.Result.Outcome
	if (review && o != "ask_peer" && o != "continue_review") || (!review && o != "answer_peer" && o != "needs_work") {
		return dispatchReply{}, structuredFormat("clarification role cannot develop, test, approve or merge")
	}
	return dispatchReply{Outcome: o, Summary: s}, nil
}
func peerLaneMessage(card *kanban.CardDetail) (string, error) {
	p := card.PeerLane
	if p == nil {
		return "", errors.New("missing peer state")
	}
	if p.Phase == kanban.EngineerDev {
		q, _ := kanban.PeerQuestion(card.Comments)
		if q == nil || q.QuestionID != p.QuestionID || q.Head != p.Head {
			return "", errors.New("current peer question missing")
		}
		return q.Text, nil
	}
	for i := len(card.Comments) - 1; i >= 0; i-- {
		var ext struct {
			Peer *kanban.PeerDialogue `json:"peer_dialogue"`
		}
		c := card.Comments[i]
		if c.AuthorKind == string(kanban.ActorAgent) && json.Unmarshal([]byte(c.Ext), &ext) == nil && ext.Peer != nil && ext.Peer.Kind == "answer" && ext.Peer.QuestionID == p.QuestionID && ext.Peer.Head == p.Head {
			return ext.Peer.Text, nil
		}
	}
	return "", errors.New("current peer answer missing")
}

// A role's peer input is durable before sending. If a prior attempt already
// wrote a native ledger record for this exact question, a fresh lease may
// reconcile it or ask for a new scoped receipt, never replay its original text.
type peerLaneIntent struct {
	QuestionID   int64  `json:"question_id"`
	Head         string `json:"head"`
	Phase        string `json:"phase"`
	BaseSequence int64  `json:"base_sequence"`
}

func (s dispatchSession) peerLaneInput(card *kanban.CardDetail, message string) (string, error) {
	p := card.PeerLane
	last, e := lastDualTurn(s)
	if e != nil {
		return "", e
	}
	var seq int64
	if last != nil {
		seq = last.Sequence
	}
	path := filepath.Join(s.dir, "peer-lane-intent.json")
	var previous peerLaneIntent
	if raw, e := os.ReadFile(path); e == nil {
		if jsonv2.Unmarshal(raw, &previous, jsonv2.RejectUnknownMembers(true)) != nil || previous.QuestionID <= 0 || !fullGitID.MatchString(previous.Head) || previous.BaseSequence < 0 || previous.BaseSequence > seq {
			return "", errDualTurnUncertain
		}
		if previous.QuestionID == p.QuestionID && previous.Head == p.Head && previous.Phase == p.Phase {
			if seq > previous.BaseSequence {
				return "The peer message for this question is already recorded in the native thread. Reconcile any uncertain turn first; no previous receipt was applied. Under this fresh clarification lease, submit only the current short structured response. Do not replay the prior peer message.", nil
			}
			return "New peer message: " + message, nil
		}
		if previous.QuestionID >= p.QuestionID {
			return "", errDualTurnUncertain
		}
	} else if !os.IsNotExist(e) {
		return "", e
	}
	intent := peerLaneIntent{QuestionID: p.QuestionID, Head: p.Head, Phase: p.Phase, BaseSequence: seq}
	raw, e := json.Marshal(intent)
	if e != nil {
		return "", e
	}
	f, e := os.CreateTemp(s.dir, ".peer-lane-intent-")
	if e != nil {
		return "", e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
	e = errors.Join(e, f.Sync(), f.Close())
	if e != nil {
		return "", e
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return "", e
	}
	if e = syncDualFolder(s.dir); e != nil {
		return "", e
	}
	return "New peer message: " + message, nil
}

func (d *dispatchRun) runPeerLane(parent context.Context, job dispatchJob) (err error) {
	core, ok := d.core.(peerLaneCore)
	if !ok {
		return errors.New("peer lane unsupported")
	}
	ctx, cancel := context.WithTimeout(parent, 80*time.Second)
	defer cancel()
	card, e := d.core.GetCardDetail(ctx, job.id)
	if e != nil {
		return e
	}
	if !card.PeerLane.Ready(time.Now()) {
		return nil
	}
	priorFence := kanban.NewPeerLaneFence(card)
	card, e = core.ClaimPeerLane(ctx, job.id, priorFence, uuid.NewV4().String())
	if e != nil {
		if errors.Is(e, kanban.ErrNotHolder) || errors.Is(e, kanban.ErrInvalidInput) {
			_ = core.ParkPeerLane(ctx, job.id, priorFence, "原同行身份或角色无法核实，未调用模型")
		}
		return e
	}
	fence := kanban.NewPeerLaneFence(card)
	monitorDone := make(chan struct{})
	monitorExited := make(chan struct{})
	defer func() { close(monitorDone); <-monitorExited }()
	go func() {
		defer close(monitorExited)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-monitorDone:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				probe, stop := context.WithTimeout(ctx, time.Second)
				latest, e := d.core.GetCardDetail(probe, job.id)
				stop()
				if e == nil && (kanban.NewPeerLaneFence(latest) != fence || latest.PeerLane.Cancelled) {
					cancel()
					return
				}
			}
		}
	}()
	defer func() {
		if err != nil {
			end, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
			defer stop()
			_ = core.ReleasePeerLane(end, job.id, fence, err.Error())
		}
	}()
	p := card.PeerLane
	review := p.Phase == kanban.EngineerReview
	participant := p.Origin.Developer
	if review {
		participant = p.Origin.Reviewer
	}
	if job.review != review || job.engineer.ID != participant.SeatID || job.engineer.RoleID != participant.RoleID {
		return errors.New("peer role authority changed")
	}
	job.profile = dispatchProfile{Host: participant.Host, Model: participant.Model, Effort: participant.Effort}
	session, e := taskDispatchSession(d.sessions, job, card.Key+"-dual")
	if e != nil {
		return e
	}
	original, e := session.peerParticipant()
	if e != nil || original != participant {
		return errors.New("original peer participant cannot be verified")
	}
	id, e := session.priorThread()
	if e != nil || id == "" {
		return errors.New("missing original native peer thread")
	}
	session.dual = true
	session.dualAutomatic = true
	session.peerOnly = true
	session.structuredReceipt = true
	session.reviewReceipt = review
	session.mustResume = true
	session.expectedNative = id
	dir := ""
	if review {
		var before string
		var cleanup func()
		dir, _, before, cleanup, e = prepareDispatchWorktree(ctx, job.project, card.Key, card.Branch, true, session, card.BaseSHA)
		if e != nil {
			return e
		}
		defer cleanup()
		if before != p.Head {
			return errors.New("peer candidate changed before review checkout")
		}
	} else {
		project, e := filepath.EvalSymlinks(job.project)
		if e != nil {
			return e
		}
		dir, e = taskWorktreePath(project, card.Key)
		if e != nil {
			return e
		}
		branch, e := gitOutput(ctx, dir, "branch", "--show-current")
		if e != nil || branch != card.Branch {
			return errors.New("original developer checkout unavailable or changed")
		}
	}
	verify := func(ctx context.Context) error {
		latest, e := d.core.GetCardDetail(ctx, card.ID)
		if e != nil {
			return e
		}
		if kanban.NewPeerLaneFence(latest) != fence || latest.PeerLane == nil || latest.PeerLane.LeaseUntilMS <= time.Now().UnixMilli() {
			return errDispatchSuperseded
		}
		if kanban.DispatchFeedbackDigest(latest.Comments, job.actor().Name) != kanban.DispatchFeedbackDigest(card.Comments, job.actor().Name) {
			return errDispatchSuperseded
		}
		head, e := gitOutput(ctx, job.project, "rev-parse", "--verify", "refs/heads/"+card.Branch+"^{commit}")
		if e != nil || head != p.Head {
			return errors.New("peer candidate ref changed")
		}
		return checkoutUnchanged(ctx, dir, p.Head)
	}
	if e = verify(ctx); e != nil {
		return e
	}
	message, e := peerLaneMessage(card)
	if e != nil {
		return e
	}
	tool, e := mcpapi.NewResultTool(peerLaneReceiptSchema(review), func(ctx context.Context, raw json.RawMessage) error {
		if _, e := parsePeerLaneReceipt(raw, review); e != nil {
			return e
		}
		return verify(ctx)
	}, 2)
	if e != nil {
		return e
	}
	session.resultTool = tool
	session.resultURL, session.stopTools, e = serveDispatchTools(tool.Handler())
	if e != nil {
		return e
	}
	defer session.stopTools()
	delta, e := session.peerLaneInput(card, message)
	if e != nil {
		return e
	}
	prompt := fmt.Sprintf("Immediate clarification only on task %s, question #%d, exact candidate %s. Resume the same role session; do not develop, edit, commit, run long tests, approve, or merge. The ordinary seat is busy/independent. Use only submit_result with the current schema. %s", card.Key, p.QuestionID, p.Head, delta)
	if review {
		prompt += "\nChoose ask_peer only for a genuine additional question within the two-question budget, or continue_review to return to normal independent review. No verdict."
	} else {
		prompt += "\nChoose answer_peer for a factual answer on the unchanged SHA, or needs_work if actual development/tests are required."
	}
	phase := "peer_development"
	if review {
		phase = "peer_review"
	}
	key := dispatchTranscriptKey{job.boardID, job.id}
	hostCtx, finish := d.transcripts.start(ctx, key, phase, job.profile)
	hostCtx = withDispatchUsage(hostCtx, d.core, key, phase)
	result, e := d.host(hostCtx, job.profile, dir, prompt, true, session)
	finish(e)
	if e != nil {
		return e
	}
	tool.Seal()
	if e = tool.Drain(ctx); e != nil {
		return e
	}
	raw, ok := tool.Accepted()
	if !ok {
		return errHostNativeResultMissing
	}
	// The actual host returns only after native terminal confirmation. A
	// fixture still must supply the accepted structured result.
	receipt, e := parsePeerLaneReceipt(raw, review)
	if e != nil {
		return e
	}
	if result.Outcome != "" && (result.Outcome != receipt.Outcome || result.Summary != receipt.Summary) {
		return errUnconfirmedRun
	}
	if e = verify(ctx); e != nil {
		return e
	}
	_, e = core.CompletePeerLane(ctx, card.ID, fence, kanban.DispatchFeedbackDigest(card.Comments, job.actor().Name), receipt.Outcome, receipt.Summary)
	return e
}

// One goroutine per pending card, separate from every ordinary worker/seat.
// The Core's durable fence also protects against another desktop instance.
func (d *dispatchRun) launchPeerLanes(ctx context.Context, s *dispatchSchedule, workers *sync.WaitGroup, done chan<- int64) {
	core, ok := d.core.(peerLaneCore)
	if !ok {
		return
	}
	if s.peerActive == nil {
		s.peerActive = map[int64]bool{}
	}
	now := time.Now()
	ordinary := map[int64]bool{}
	for _, id := range s.active {
		ordinary[id] = true
	}
	for _, board := range s.boards {
		for _, card := range board.snapshot.Cards {
			p := card.PeerLane
			if p == nil || p.Blocked != "" || s.peerActive[card.ID] || ordinary[card.ID] {
				continue
			}
			park := func(problem string) {
				id := card.ID
				f := kanban.PeerLaneFence{Version: card.Version, QuestionID: p.QuestionID, Head: p.Head, Phase: p.Phase, Owner: p.Owner}
				s.peerActive[id] = true
				workers.Go(func() {
					if e := core.ParkPeerLane(ctx, id, f, problem); e != nil && !errors.Is(e, context.Canceled) {
						slog.Warn("could not park peer lane", "card", id, "error", e)
					}
					select {
					case done <- id:
					case <-ctx.Done():
					}
				})
			}
			if p.Cancelled {
				if p.LeaseUntilMS <= now.UnixMilli() {
					park("同行澄清停止请求已到期")
				}
				continue
			}
			if p.LeaseUntilMS <= now.UnixMilli() && p.Attempts >= kanban.PeerLaneMaxAttempts {
				park("同行澄清租约重试耗尽，原会话和证据仍保留")
				continue
			}
			if !p.Ready(now) || card.Waiting || card.HumanGate || card.HumanOnly || card.Done {
				continue
			}
			review := p.Phase == kanban.EngineerReview
			seatID := p.Origin.Developer.SeatID
			if review {
				seatID = p.Origin.Reviewer.SeatID
			}
			i := slices.IndexFunc(board.snapshot.Engineers, func(e *kanban.Engineer) bool { return e.ID == seatID })
			if i < 0 {
				park("原同行角色已不在当前招募团队，不能更换角色或模型")
				continue
			}
			job := dispatchJob{id: card.ID, boardID: board.snapshot.ID, cardKey: card.Key, review: review, flow: board.flow, project: board.snapshot.ProjectPath, projectDescription: board.snapshot.Description, engineer: *board.snapshot.Engineers[i]}
			s.peerActive[card.ID] = true
			workers.Go(func() {
				if err := d.runPeerLane(ctx, job); err != nil && !errors.Is(err, context.Canceled) {
					slog.Warn("peer clarification did not complete", "card", job.cardKey, "error", err)
				}
				select {
				case done <- job.id:
				case <-ctx.Done():
				}
			})
		}
	}
}
