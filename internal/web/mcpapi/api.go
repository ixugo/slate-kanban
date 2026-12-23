// Package mcpapi 是看板领域的 MCP 适配器：agent 通过它读写看板，和 REST 一样只做
// "取身份、调 Core、转换结果"，权限判断和字段校验都留在 Core 里。
package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/lifecycle"
	"slate-kanban/skills"
)

const (
	// serverName 是 MCP 服务对外的名称，host 的界面里会显示它，工具名前面通常也会带上它。
	serverName = "slate"
	// serverTitle 是给人看的服务名称。
	serverTitle = "Slate 看板"
	// sessionTimeout 是会话空闲多久后自动关闭。会话只占很少的内存，所以放宽到 6 小时，
	// agent 长时间没活干时不必频繁重新初始化；过期后客户端按协议重新初始化即可。
	sessionTimeout = 6 * time.Hour
	// maxRequestBody 是请求体的大小上限（字节），和 /api/v1 一致。看板里的内容都是文本，1 MiB 绰绰有余。
	maxRequestBody = 1 << 20
	// boardURITemplate 是看板资源的地址模板，读取它得到整板快照，订阅它得到"看板有更新"的通知。
	boardURITemplate = "slate://boards/{board_id}"
)

// view 是工具的视图：不同身份看到不同的工具，agent 只看到自己能用的，不被管理工具占满上下文。
// 视图只是减少干扰，不是安全边界，真正的权限判断在 Core 里。
type view string

const (
	// viewAgent 是工作视图的代号：读取、拉取更新、领取和处理任务。
	viewAgent view = "agent"
	// viewAdmin 是管理视图的代号：读取和全部管理操作。
	viewAdmin view = "admin"
)

// API 持有看板业务入口与 HTTP 会话共用的资源通知器。
type API struct {
	local    LocalTools
	window   *contextWindow
	core     kanban.Core
	version  string
	notifier *notifier
	schemas  *mcp.SchemaCache
	handler  http.Handler
}

// config 是 New 的可选配置。
type config struct {
	notifyDelay time.Duration
}

// Option 调整 API 的可选行为。生产环境不需要传，主要给测试用。
type Option func(*config)

// WithNotifyDelay 设置通知的合并窗口，默认 200 毫秒。测试里调大它，才能稳定地验证"窗口内的多次更新只发一条"，
// 调小它，测试才不用干等。不是正数的值被忽略。
func WithNotifyDelay(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.notifyDelay = d
		}
	}
}

// New 创建 MCP 适配器。version 是服务的构建版本号。
// 它会在 core 上注册观察者，所以必须在开始处理请求之前调用，并且同一个 core 只能调用一次。
// 返回的函数用来在服务退出时停止通知器，可以重复调用。
func New(core kanban.Core, version string, opts ...Option) (API, func()) {
	cfg := config{notifyDelay: defaultNotifyDelay}
	for _, opt := range opts {
		opt(&cfg)
	}
	a := API{core: core, version: version, notifier: newNotifier(cfg.notifyDelay), schemas: mcp.NewSchemaCache()}
	a.handler = a.newHandler()
	core.Observe(observerKey, a.notifier.mark)
	return a, a.notifier.close
}

// Handler 返回挂在 /mcp 上的 HTTP 处理器。
func (a API) Handler() http.Handler {
	return a.handler
}

// newServer 为每个逻辑会话创建一个 Server。SDK 的注册表属于 Server，
// 因此在一个会话披露管理工具不会改变同名 agent 的其他会话。
func (a API) newServer(v view) *mcp.Server {
	a.window = &contextWindow{}
	var s *mcp.Server
	caps := &mcp.ServerCapabilities{Logging: &mcp.LoggingCapabilities{}}
	caps.AddExtension(skills.ExtensionID, nil)
	s = mcp.NewServer(&mcp.Implementation{Name: serverName, Title: serverTitle, Version: a.version}, &mcp.ServerOptions{
		Instructions: instructionsFor(v),
		Capabilities: caps,
		SchemaCache:  a.schemas,
		SubscribeHandler: func(ctx context.Context, req *mcp.SubscribeRequest) error {
			if err := a.subscribe(ctx, req); err != nil {
				return err
			}
			a.notifier.track(s, req.Session)
			return nil
		},
		UnsubscribeHandler: a.unsubscribe,
	})
	a.registerResources(s)
	a.registerSkills(s, v)
	a.registerScheduleTools(s)
	a.registerReadTools(s, v)
	a.registerDispatch(s, v)
	a.registerWorkTools(s, v)
	a.registerCreateBoard(s)
	a.registerImageTools(s)
	if v == viewAdmin {
		a.registerAdminTools(s)
	} else {
		a.registerSyncTools(s)
		a.registerManagementDisclosure(s)
	}
	return s
}

// newHandler 组装 HTTP 处理器：先校验网址上的 name/role，再交给 SDK 处理会话和协议。
// 关闭 SDK 自带的 localhost Host 校验，Host 不做限制。
// 通知流（GET）随服务关闭而结束，见 limitStream。
func (a API) newHandler() http.Handler {
	sdk := mcp.NewStreamableHTTPHandler(a.serverFor, &mcp.StreamableHTTPOptions{
		JSONResponse:               true,
		DisableLocalhostProtection: true,
		SessionTimeout:             sessionTimeout,
		MaxRequestBodyBytes:        maxRequestBody,
	})
	return identityMiddleware(bearerGate(limitStream(sdk)))
}

// limitStream 给通知流加生命周期限制。通知流是客户端用 GET 打开、一直挂着的连接；
// 其他请求（POST 的 JSON 响应、DELETE）都是一问一答，不受影响。服务开始关闭时立刻结束。
func limitStream(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		bound, stopBind := lifecycle.Bind(r.Context())
		defer stopBind()
		ctx, end := context.WithCancel(bound)
		defer end()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// serverFor 创建会话。旧管理端点仍可迁移，默认接入使用按需披露。
func (a API) serverFor(r *http.Request) *mcp.Server {
	if local, ok := r.Context().Value(localKey{}).(LocalTools); ok {
		a.local = local
	}
	if r.Header.Get(headerViewRole) == "manager" {
		return a.newServer(viewAdmin)
	}
	s := a.newServer(viewAgent)
	if local, ok := r.Context().Value(localKey{}).(LocalTools); ok {
		local.register(s)
	}
	return s
}

// Per-run tool sets are immutable, unlike the shared board MCP server. Do
// not advertise tools/list_changed, which makes recent stateless SDK clients
// open a long-lived subscriptions/listen POST even though nothing can change.
func newScopedToolServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "slate", Version: "1"}, &mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
}

func scopedToolHTTP(s *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, PropagateRequestCancellation: true, MaxRequestBodyBytes: 256 << 10})
}

// Preparation exposes only missing fields for a single claimed card.
func Preparation(search func([]string) ([]kanban.PreparationHit, error), update func([]int64, []string) error, results ...*ResultTool) http.Handler {
	s := newScopedToolServer()
	if search != nil {
		type query struct {
			Keywords []string `json:"keywords"`
		}
		mcp.AddTool(s, &mcp.Tool{Name: "search_cards", Description: "Search this board once by 1–8 literal keywords in title or description."}, func(_ context.Context, _ *mcp.CallToolRequest, in query) (*mcp.CallToolResult, any, error) {
			hits, err := search(in.Keywords)
			return nil, hits, err
		})
	}
	type patch struct {
		WaitsOn []int64  `json:"waits_on,omitempty"`
		Tags    []string `json:"tags,omitempty"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "update_card", Description: "Fill missing waits_on (candidate IDs) or tags (names) on the assigned card only."}, func(_ context.Context, _ *mcp.CallToolRequest, in patch) (*mcp.CallToolResult, any, error) {
		return nil, map[string]bool{"saved": true}, update(in.WaitsOn, in.Tags)
	})
	for _, result := range results {
		result.register(s)
	}
	handler := scopedToolHTTP(s)
	for _, result := range results {
		if result != nil {
			handler = result.ObserveRequests(handler)
		}
	}
	return handler
}

// ReviewTools is the compatible local static tool entry point.
func ReviewTools(search func([]string) ([]kanban.PreparationHit, error), block func(kanban.ReviewDeferral) ([]string, error), results ...*ResultTool) http.Handler {
	h, _ := ReviewToolsScoped(func(_ context.Context, words []string) ([]kanban.PreparationHit, error) { return search(words) }, func(_ context.Context, in kanban.ReviewDeferral) ([]string, error) { return block(in) }, ReviewToolHooks{}, results...)
	return h
}

// ReviewToolsScoped cannot approve, deliver, edit arbitrary cards or choose
// column IDs. Serialize only business callbacks: discovery, SSE subscriptions,
// malformed requests and client disconnects must never own the operation gate.
// The returned drain function lets the owner cancel and wait for a business
// callback to finish before inspecting state or publishing any handoff.
type ReviewToolHooks struct {
	BeforeDefer      func()
	DeferGateFailure func(error)
}

func ReviewToolsScoped(search func(context.Context, []string) ([]kanban.PreparationHit, error), block func(context.Context, kanban.ReviewDeferral) ([]string, error), hooks ReviewToolHooks, results ...*ResultTool) (http.Handler, func(context.Context) error) {
	return reviewToolsScoped(newScopedToolServer(), search, block, hooks, results...)
}

func reviewToolsScoped(s *mcp.Server, search func(context.Context, []string) ([]kanban.PreparationHit, error), block func(context.Context, kanban.ReviewDeferral) ([]string, error), hooks ReviewToolHooks, results ...*ResultTool) (http.Handler, func(context.Context) error) {
	gate := newScopedOperationGate()
	type query struct {
		Keywords []string `json:"keywords"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "search_cards", Description: "Find existing prerequisites on this board by title or description."}, func(ctx context.Context, _ *mcp.CallToolRequest, in query) (*mcp.CallToolResult, any, error) {
		if len(in.Keywords) == 0 {
			return nil, nil, kanban.ErrInvalidInput
		}
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		release, err := gate.acquire(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer release()
		hits, err := search(ctx, in.Keywords)
		return nil, hits, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "defer_review", Description: "Atomically reuse existing_ids, create necessary todos, append dependencies and evidence, and pause this review. Resume must be review or development."}, func(ctx context.Context, _ *mcp.CallToolRequest, in kanban.ReviewDeferral) (*mcp.CallToolResult, any, error) {
		if hooks.BeforeDefer != nil {
			hooks.BeforeDefer()
		}
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		release, err := gate.acquire(ctx)
		if err != nil {
			if hooks.DeferGateFailure != nil {
				hooks.DeferGateFailure(err)
			}
			return nil, nil, err
		}
		defer release()
		keys, err := block(ctx, in)
		if err != nil && hooks.DeferGateFailure != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ctx.Err() != nil) {
			hooks.DeferGateFailure(err)
		}
		return nil, map[string]any{"waiting_for": keys}, err
	})
	for _, result := range results {
		result.register(s, gate)
	}
	drain := func(ctx context.Context) error {
		release, err := gate.acquire(ctx)
		if err == nil {
			release()
		}
		return err
	}
	handler := scopedToolHTTP(s)
	for _, result := range results {
		if result != nil {
			handler = result.ObserveRequests(handler)
		}
	}
	if hooks.BeforeDefer != nil {
		handler = observeReviewDeferral(handler, hooks.BeforeDefer)
	}
	return handler, drain
}

// Mark an explicit deferral attempt before SDK scheduling or waiting for the
// business gate. A client that times out before that callback runs must not
// be able to report a passing review as though it never requested deferral.
func observeReviewDeferral(next http.Handler, observed func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		const limit = 256 << 10
		raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		_ = r.Body.Close()
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "invalid request body", http.StatusBadRequest)
			}
			return
		}
		if len(raw) > limit {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		calls := []json.RawMessage{raw}
		if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
			if jsonv2.Unmarshal(raw, &calls) != nil {
				calls = nil
			}
		}
		for _, call := range calls {
			var req struct {
				JSONRPC string `json:"jsonrpc"`
				Method  string `json:"method"`
				Params  struct {
					Name string `json:"name"`
				} `json:"params"`
			}
			if jsonv2.Unmarshal(call, &req) == nil && req.JSONRPC == "2.0" && req.Method == "tools/call" && req.Params.Name == "defer_review" {
				observed()
				break
			}
		}
		next.ServeHTTP(w, r)
	})
}
