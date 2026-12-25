# 守卫的精简运行模式

仅影响独立的调度器守卫；研发、审查仍使用原工具配置。守卫不在项目工作目录执行，不写代码、不测试、不合并、不移动其他任务，也不能代替审查或人工验收。它凭当前任务的可核对信息，决定一次有预算的定向恢复、依赖或收件箱。

## 初始信息与范围

* 全量保留原始任务需求、已确认决定及人工授权/限制，明确当前证据类型、交付范围、依赖、失败累计次数、当前阻塞项、实际程序校验错误与前次守卫结论。
* 普通历史评论只带同卡 ID、作者类型及短预览；最新评论、当前程序校验证据提供稍长预览。确有需要才按 ID 分页调用只读 `get_guard_evidence`，每页 2048 Unicode 字符，最多16次。提交时若引用已截断评论，至少实际查阅该评论一页；不能猜测证据。只读工具每次按租约、卡版本和反馈摘要核验，不能读隔壁任务；已提交决策后封存。人工授权原文不截断，极端超限时安全拒绝而非遗漏批准限制。
* 验收矩阵提供当前断言、研发/审查状态、最新记录结果及来源评论 ID。未指定真实当前制品条件时只能是历史证据，不能当作当前通过。
* 提供最近24次真实模型调用计量及全历史合计/覆盖度。仅供应商最终事件贡献 Token；未知为 null，普通输入采用每轮实际输入减缓存读写的方法。可用的最近24次本机执行耗时另列，不误把不同来源的时间与 Token 独立行强行配对或称为同一审查轮。
* 仅通过当前单卡局部 MCP 的 `submit_result` 提交严格 ReviewGuardDecision（即正式的守卫决策能力，不是通用任务写入能力）。该临时 endpoint 除 `get_guard_evidence` 和 `submit_result` 外不发布其他工具。Core 仍独立检查租约、版本、反馈摘要、当前目标、依赖范围与预算并原子应用。3次技术失败之前不介入；第4次按照原有预算规则启动；程序校验独立计数。格式纠正及守卫重试上限不变。

## 各宿主隔离边界

在 PG506 的实际已安装版本进行无模型 CLI 帮助/配置解析检查，全部修改只在当前进程使用，未写用户全局配置：

| 宿主 | 本机版本 | 守卫限定 |
|---|---|---|
| Codex | 0.180.0 | 保留 read-only 沙箱、审批 never、临时目录、ephemeral，使用已支持的 shell_tool、plugins、multi_agent、multi_agent_v2、skill_mcp_dependency_install、external_agent_memory_import feature 禁用及 web_search=disabled。配置合并并不会自动删除其他 MCP，先用本地 config-only `codex mcp list --json` 探查名称，使用唯一局部 server 并逐个禁用其他已启用 server，再次验证实际生效配置只有该临时 server。不能安全隔离时不启动模型。**没发现稳定且可靠的全局 skills-discovery 全关开关；不使用开发中的 feature，也不覆盖系统/管理配置。全局指令仍可能出现，不能声称系统 token 已全部移除。** 禁止 shell、read-only 沙箱与精确 MCP 仍有效。|
| Claude Code | 2.1.352 | `--restricted --disable-slash-commands --tools "" --strict-mcp-config`，仅列局部 MCP 工具，权限 dontAsk。官方 restricted 模式保留管理设置并忽略普通用户/项目设置，关闭内建代码/网络工具；不会为节省 token 使用更换认证的 bare 模式。管理插件及系统策略仍然生效，不宣称移除。|
| Pi | 1.6.1 | `--no-skills --no-extensions --no-context-files --no-mcp --no-builtin-tools --no-prompt-templates`，仅显式 Slate extension 与工具允许列表。本机非推理 --help 探针验证 no-extensions 后显式 extension 仍加载。|
| Oh My Pi | 19.8.11 | `--no-skills --no-extensions --no-context-files --no-rules --no-lsp --no-pty --only-mcp <唯一不存在的临时名称>`，只指定 Slate 显式 extension 和允许列表。不直接使用会把显式 custom extension 一同关闭的 --no-tools。实际 --help 接受这些参数；render-system 是不同的子命令，不支持用主 CLI 参数证明实际显式扩展注册，故目前只验证了 CLI 参数和假宿主隔离携带的 extension，并未进行真实模型回执验证。|

官方资料：[Codex 插件配置](https://developers.openai.com/plugins/build/plugins)、[Claude Code CLI reference](https://code.claude.com/docs/en/cli-reference)、Pi/OMP 以已安装版本 `--help` 的实际行为为准。所有模型、档位及默认高档位选择沿用现有机制。没有调用付费模型；宿主能力变化时应重新走无模型配置/参数检查，而不是猜测开关。若管理配置在检查之后被外界修改，本机 CLI 的配置快照不是一个操作系统级安全边界。

## 确定性验证

使用真实 Go Core、局部 HTTP MCP、四种假 CLI 子进程（捕获实际 args、显式 extension 源和允许列表），不进行模型推理。十条长测试证据的同卡合成夹具：旧初始卡片与审查状态 JSON 78,964 bytes，新 3,722 bytes，减少约95.3%。这是确定性载荷**字节**差异，不等价于真实模型计费 Token，也不证明生产所有卡都会有同样降幅。

运行 `go test ./desktop ./internal/core/kanban ./internal/web/mcpapi -run 'TestGuard|TestDesktopGuard|TestReviewGuard|TestValidationGuard' -count=1`。重用原守卫3/4轮判定、模型继承和原Core依赖、继续与收件箱决策门禁；新增字段/作用域及非审批隔离不改变旧研发或审查profile。
