package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"uuid"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

type planAttempt struct {
	Stage        string `json:"desktop_plan_attempt"`
	Requirements string `json:"requirements"`
}

// 只比较需求，不把租约、开工、评论、自动关联等运行数据计作新需求。
func planningKey(card *kanban.CardDetail, job dispatchJob) planAttempt {
	raw, _ := json.Marshal([]any{strings.TrimSpace(card.Title), strings.TrimSpace(card.Description), card.Iteration, card.ColumnInstruction, card.WaitsOn, card.EvidenceType, card.URL, job.projectDescription})
	return planAttempt{job.stageName(), cardDescriptionHash(string(raw))}
}

func (d *dispatchRun) tryPlanning(ctx context.Context, job dispatchJob, card *kanban.CardDetail, dir, related, peer, lang string) error {
	key := planningKey(card, job)
	prior := false
	for _, c := range card.Comments {
		if c.AuthorKind != string(kanban.ActorAgent) || c.Body != "" {
			continue
		}
		var marker planAttempt
		if json.Unmarshal([]byte(c.Ext), &marker) == nil && marker.Stage == key.Stage {
			prior = true
			if marker == key {
				return nil
			}
		}
	}
	ext, _ := json.Marshal(key)
	if _, err := d.checkDispatchContext(ctx, job, card); err != nil {
		return err
	}
	if _, err := d.core.AddPlanningComment(ctx, job.actor(), card, "", string(ext)); err != nil {
		if ctx.Err() != nil || errors.Is(err, kanban.ErrCardVersionConflict) || errors.Is(err, kanban.ErrNotHolder) {
			return errDispatchPlanSuperseded
		}
		// Skip optional planning if persistence is unavailable. The caller rechecks the live card.
		return nil
	}
	if !prior {
		if _, legacy := findReusableDevelopmentPlan(card, job); legacy {
			return nil
		}
	}
	planCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	profile := job.profile.forPhase(planCtx, "plan")
	hostCtx, finish := d.transcripts.start(planCtx, dispatchTranscriptKey{card.BoardID, job.id}, "plan", profile)
	url, closeServer, err := d.servePlanComments(hostCtx, job, card)
	if err == nil {
		defer closeServer()
		prompt := dispatchPrompt(job, card, related, true, lang) + peer
		_, err = d.host(hostCtx, profile, dir, prompt, true, dispatchSession{planURL: url})
	}
	finish(err)
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return errDispatchPlanSuperseded
	}
	return nil
}

// Only the current planner receives this ephemeral loopback capability.
func (d *dispatchRun) servePlanComments(ctx context.Context, job dispatchJob, card *kanban.CardDetail) (string, func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	path := "/" + uuid.NewV4().String()
	var mu sync.Mutex
	var saved *kanban.CommentWriteResult
	handler := mcpapi.PlanningComments(func(id int64, body string) (*kanban.CommentWriteResult, error) {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil || id != card.ID || strings.TrimSpace(body) == "" {
			return nil, kanban.ErrInvalidInput
		}
		if saved != nil {
			if saved.Comment.Body == strings.TrimSpace(body) {
				return saved, nil
			}
			return nil, kanban.ErrInvalidInput
		}
		if _, err := d.checkDispatchPlan(ctx, job, card); err != nil {
			return nil, err
		}
		written, err := d.core.AddPlanningComment(ctx, job.actor(), card, body, "")
		if err == nil {
			saved = written
		}
		return written, err
	})
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.Header.Get("Origin") != "" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		handler.ServeHTTP(w, r)
	})}
	go server.Serve(listener)
	return "http://" + listener.Addr().String() + path, func() { _ = server.Close() }, nil
}

// Pi does not provide the same HTTP MCP switch as Codex/Claude. Expose only
// this one tool through its per-run extension API, without enabling shell/write.
const piPlanningTool = `export default function(pi) {
 pi.registerTool({
  name:"comment_card", label:"Slate", description:"Post the plan to the assigned Slate card",
  parameters:{type:"object",properties:{card_id:{type:"integer"},body:{type:"string"}},required:["card_id","body"],additionalProperties:false},
  async execute(_id,args,signal) {
   const response=await fetch(%q,{method:"POST",signal,headers:{"Content-Type":"application/json","Accept":"application/json, text/event-stream"},
    body:JSON.stringify({jsonrpc:"2.0",id:1,method:"tools/call",params:{name:"comment_card",arguments:args}})})
   const data=await response.json()
   if (!response.ok||data.error||data.result?.isError) throw new Error("Slate comment rejected")
   return {content:data.result.content,details:{}}
  }
 })
}`
