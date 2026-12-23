package mcpapi

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"slate-kanban/internal/core/kanban"
)

// boardIn 是 get_board 的入参。
type boardIn struct {
	contextCursor
	BoardID            int64 `json:"board_id" jsonschema:"看板编号"`
	IncludeWatchPrompt *bool `json:"include_watch_prompt,omitempty" jsonschema:"首次及重置默认返回守候说明；true 强制返回，false 省略"`
}

type listBoardsIn struct {
	Summary *bool `json:"summary,omitempty" jsonschema:"默认仅返回编号、名称、标识、路径；false 附项目说明和审查风险"`
}

// cardIn 是只需要任务编号的工具的入参。
type cardIn struct {
	CardID int64 `json:"card_id" jsonschema:"任务编号，是数字 id，不是 SLATE-12 这样的 key；list_cards 的结果里两个都有"`
}

// listCardsIn 是 list_cards 的入参。
type listCardsIn struct {
	BoardID int64  `json:"board_id" jsonschema:"看板编号，来自 list_boards"`
	Query   string `json:"query,omitempty" jsonschema:"搜索词和筛选条件。#164 或 164 精确匹配编号，或标题、描述、标签包含 164。不填列出全部"`
	Limit   int    `json:"limit,omitempty" jsonschema:"最多返回几个，默认 10，最多 30；还有更多时 truncated 为 true，收紧筛选条件再取下一批"`
}

// whoamiOut 是 whoami 的输出。
type whoamiOut struct {
	SkillDigest string           `json:"skill_digest"`
	Tools       []string         `json:"tools"`
	Name        string           `json:"name"`
	Kind        kanban.ActorKind `json:"kind"`
	View        view             `json:"view"`
	Version     string           `json:"server_version"`
	BoardURI    string           `json:"board_resource_template"`
}

// boardsOut 是 list_boards 的输出，列表外面包一层对象，因为结构化输出要求是对象。
type boardsOut struct {
	Boards []boardInfo `json:"boards"`
}

type boardSummary struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	ProjectPath string `json:"project_path"`
}

type boardSummariesOut struct {
	Boards []boardSummary `json:"boards"`
}

// cardsOut 是 list_cards 的输出：摘要列表，加上命中总数和是否被截断，调用方可以收紧筛选条件再查。
type cardsOut struct {
	Cards     []cardSummary `json:"cards"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated"`
}

// registerReadTools 注册所有连接共用的读取工具。
func (a API) registerReadTools(s *mcp.Server, v view) {
	s.AddReceivingMiddleware(sessionCapabilities)
	register(s, spec{
		name: "whoami", kind: kindRead,
		desc: "核对身份、服务版本、技能摘要、会话当前工具清单和看板资源 URI 模板。",
	}, a.whoami(v))
	register(s, spec{
		name: "list_boards", kind: kindRead,
		desc: "列出看板。默认返回定位摘要；详细设置用 get_board。",
	}, a.listBoards)
	register(s, spec{
		name: "get_board", kind: kindRead,
		desc: "读取看板、列指令与工程师名册。守候用 watch_prompt，普通查询可省略。",
	}, a.getBoard)
	register(s, spec{
		name: "list_cards", kind: kindRead,
		desc: "搜索或筛选看板任务，按看板顺序返回摘要。query 支持 #164 或 164 搜索编号、引号短语、减号取反、字段过滤和竖线多选。" +
			"例如 col:进行中 is:free -is:waiting。完整语法见 skill。",
	}, a.listCards)
	register(s, spec{
		name: "get_card", kind: kindRead,
		desc: "读取任务或上下文差量。领取已含详情，评论变动独立于版本。",
	}, a.getCard)
}

type sessionToolsKey struct{}

// sessionCapabilities 只在身份核验时从当前会话读取实时目录，兼容动态注册和本机工具。
// 调用下一层的 tools/list 不会重新进入 whoami，时间和空间与可见工具数成正比。
func sessionCapabilities(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok || call.Params == nil || call.Params.Name != "whoami" {
			return next(ctx, method, req)
		}
		list := &mcp.ListToolsRequest{Session: call.Session, Extra: call.Extra, Params: &mcp.ListToolsParams{Meta: call.Params.Meta}}
		names := []string{}
		for {
			result, err := next(ctx, "tools/list", list)
			if err != nil {
				return nil, err
			}
			page := result.(*mcp.ListToolsResult)
			for _, tool := range page.Tools {
				names = append(names, tool.Name)
			}
			if page.NextCursor == "" {
				break
			}
			list.Params.Cursor = page.NextCursor
		}
		return next(context.WithValue(ctx, sessionToolsKey{}, names), method, req)
	}
}

// whoami 返回调用者的身份和当前视图。身份来自 URL 的 ?name= / ?role=，不来自入参，所以没有入参。
func (a API) whoami(v view) func(context.Context, kanban.Actor, struct{}) (any, error) {
	return func(ctx context.Context, actor kanban.Actor, _ struct{}) (any, error) {
		names, ok := ctx.Value(sessionToolsKey{}).([]string)
		if !ok {
			return nil, fmt.Errorf("无法读取当前会话工具清单")
		}
		return whoamiOut{
			SkillDigest: skillVersion, Tools: names,
			Name: actor.Name, Kind: actor.Kind, View: v,
			Version: a.version, BoardURI: boardURITemplate,
		}, nil
	}
}

// listBoards 返回全部看板。没有看板时是空数组，不是 null。
func (a API) listBoards(ctx context.Context, _ kanban.Actor, in listBoardsIn) (any, error) {
	boards, err := a.core.ListBoards(ctx)
	if err != nil {
		return nil, err
	}
	if in.Summary == nil || *in.Summary {
		out := make([]boardSummary, 0, len(boards))
		for _, board := range boards {
			out = append(out, boardSummary{ID: board.ID, Name: board.Name, Slug: board.Slug, ProjectPath: board.ProjectPath})
		}
		return boardSummariesOut{Boards: out}, nil
	}
	out := make([]boardInfo, len(boards))
	for i, b := range boards {
		out[i] = infoOf(b)
	}
	return boardsOut{Boards: out}, nil
}

// The bootstrap prompt is response metadata, not board state. Changing
// include_watch_prompt must not invalidate a cursor or emit a null patch.
func (a API) getBoard(ctx context.Context, actor kanban.Actor, in boardIn) (any, error) {
	detail, err := a.core.GetBoard(ctx, in.BoardID)
	if err != nil {
		return nil, err
	}
	out := boardOut{boardContext: contextOf(kanban.WithEffectivePrompts(detail))}
	prompt := func() string {
		if skillsAware(ctx) {
			return skillWatchPromptOf(detail)
		}
		return watchPromptOf(detail)
	}
	if in.Delta || in.Cursor != "" {
		out.SkillDigest = skillVersion
		patch, err := a.difference(actor, fmt.Sprintf("board:%d", in.BoardID), in.Cursor, out, []string{"id"}, nil)
		if err != nil {
			return nil, err
		}
		if (in.IncludeWatchPrompt == nil && patch["reset"] == true) || (in.IncludeWatchPrompt != nil && *in.IncludeWatchPrompt) {
			patch["watch_prompt"] = prompt()
		}
		return patch, nil
	}
	if in.IncludeWatchPrompt == nil || *in.IncludeWatchPrompt {
		out.WatchPrompt = prompt()
	}
	return out, nil
}

// listCards 按筛选条件列出任务摘要。数量默认 10、最多 30，保护 agent 的上下文。
func (a API) listCards(ctx context.Context, _ kanban.Actor, in listCardsIn) (any, error) {
	list, err := a.core.ListCards(ctx, in.BoardID, kanban.ListCardsInput{Query: in.Query, Limit: clampListLimit(in.Limit)})
	if err != nil {
		return nil, err
	}
	return cardsOut{Cards: summarizeAll(list.Cards), Total: list.Total, Truncated: list.Truncated}, nil
}

// getCard 返回任务的完整信息：全文、评论、依赖和所在列的指令，并附上「任务不清楚先反馈」的提示。
type readCardIn struct {
	cardIn
	contextCursor
	CommentID int64  `json:"comment_id,omitempty" jsonschema:"按本卡评论 ID 取原始证据"`
	Limit     int    `json:"comment_limit,omitempty" jsonschema:"与 after_id 同用的评论分页条数"`
	AfterID   *int64 `json:"after_id,omitempty" jsonschema:"仅取此评论 ID 之后的评论；同步删除用 context_cursor"`
}

func (a API) getCard(ctx context.Context, actor kanban.Actor, in readCardIn) (any, error) {
	detail, err := a.core.GetCardDetail(ctx, in.CardID)
	if err != nil {
		return nil, err
	}
	if in.CommentID != 0 {
		for _, c := range detail.Comments {
			if c.ID == in.CommentID {
				return c, nil
			}
		}
		return nil, kanban.ErrInvalidInput.WithMsg("任务中找不到该评论")
	}
	if in.AfterID != nil {
		i := 0
		for i < len(detail.Comments) && detail.Comments[i].ID <= *in.AfterID {
			i++
		}
		end := len(detail.Comments)
		if in.Limit > 0 && in.Limit < end-i {
			end = i + in.Limit
		}
		return map[string]any{"id": detail.ID, "has_more": end < len(detail.Comments), "comments": commentsOf(detail.Comments[i:end]), "human_digest": kanban.HumanDigest(detail.Comments)}, nil
	}
	return a.cardResult(actor, in.contextCursor, detail)
}
