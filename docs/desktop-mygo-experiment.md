# Slate Desktop：MyGo 宿主实验

日期：2026-12-11。分支 `desktop-mygo`，实验基于 Slate v0.4.1（上游 7d9a8c4），锁定 MyGo v1.0.0-beta.11，Go 1.27.4 实测（最低 1.27.3）。实验仅替换原生桌面宿主，不替换 React 或 Go HTTP/MCP 服务，不迁移 SQLite、配置和附件；MyGo 使用独立 WebView 缓存目录，因此不会改动 Wails 的 WebView profile（网页 localStorage 不自动搬迁）。

## 实验时的构建方式

> 以下命令记录当时的默认值。自 v0.6.0 起，正式版本和默认构建均使用 Wails 3。复现实验请显式设置 `SLATE_DESKTOP_HOST=mygo`。

- `make desktop/build`：默认 MyGo。
- `SLATE_DESKTOP_HOST=wails make desktop/build`：原 Wails 宿主。两者输出目录相同，对比时先另存。
- Linux 安装包：`UPX_BIN= make desktop/asset/linux_amd64 TAG=v0.4.1`；Wails 增加 `SLATE_DESKTOP_HOST=wails`。无 UPX 时可使用相同的无压缩二进制及 tar.gz 算法比较。
- 原生窗口、菜单、语言、macOS 托盘、单实例、外链、服务退出和原更新协议都保留；MyGo 特有逻辑集中在 `desktop/window_mygo.go`，两宿主通过 build tag 选择。macOS/Windows 实机行为仍需验收。

## Linux amd64 实测（原纯 WebView 宿主实验）

> 此处数字来自仅替换宿主层的阶段，不代表后续混合原生 UI 的性能。

相同版本、React 生产构建、Go 模块及优化参数（`-trimpath -ldflags "-s -w -X main.buildVersion=v0.4.1"`，仅 MyGo 额外增加 `slate_mygo`）。禁用 UPX。两者实测均加载 GTK4 和 WebKitGTK 6.0（libgtk-4.so.1.1800.6、libwebkitgtk-6.0.so.4.19.6）。原生图形桌面，不使用 Chromium 或无界面替代；临时用户态运行库只读挂载，不改动系统安装。相同独立演示数据库及每次新 WebView 用户目录，交替启动 5 次/宿主。文件系统缓存为热缓存，并非系统冷启动。

开始计时到真实 UI 的项目标题、header、main 已出现并经过两次 requestAnimationFrame，再由本地 HTTP probe 写时间戳。包含相同启动包装器耗时。等待 UI ready 后 5 秒，收集宿主及其所有子进程的 PSS 和 RSS，连续 3 次取中位数，再取 5 轮中位数。PSS 按比例分摊共享页，RSS 为各进程 RSS 之和（会重复计入共享页）。相同 stripped 二进制分别以同样的确定性 tar.gz/gzip -9 归档，不计系统共享 WebView/GTK 运行库；这不是 Windows ZIP 或 macOS DMG 的结果。

| 指标（中位数） | Wails | MyGo | MyGo 降幅 |
|---|---:|---:|---:|
| UI 可用时间 | 3.457 s | 1.591 s | 54.0% |
| 空闲 PSS | 415.64 MiB | 238.59 MiB | 42.6% |
| 空闲 RSS（合计） | 560.14 MiB | 354.86 MiB | 36.6% |
| stripped 二进制 | 36,405,511 B | 36,360,455 B | 0.12% |
| tar.gz | 13,918,774 B | 13,881,433 B | 0.27% |

原始样本（秒 / PSS MiB / RSS MiB）：

| 轮次 | Wails | MyGo |
|---|---|---|
| 1 | 3.872 / 409.3 / 550.2 | 1.591 / 244.7 / 360.9 |
| 2 | 2.876 / 416.8 / 562.0 | 1.436 / 237.3 / 353.9 |
| 3 | 3.457 / 415.6 / 556.8 | 1.960 / 241.2 / 357.2 |
| 4 | 2.866 / 415.4 / 560.1 | 1.160 / 238.6 / 354.9 |
| 5 | 4.272 / 428.6 / 573.0 | 1.643 / 238.3 / 354.5 |

测量 probe 默认关闭；本地实验指定 `SLATE_DESKTOP_BENCH_READY_FILE`（可写时间戳文件路径）和 `SLATE_DESKTOP_BENCH_TEXT`（界面中的测试项目名称），从启动调用前计时至该文件产生；每次删除旧时间戳，并为两宿主准备相同的数据和独立 profile。它只接受本地连接与 Slate 同源 POST，随机路径，不暴露普通运行接口。测试覆盖关闭状态、同源/本地判断和只写一次。

## 验证

- Linux MyGo 原生窗口：项目、看板折叠、交付证据卡、聊天/工具选择、Agent、定时任务、设置语言切换，实际通过 UI 创建任务并查询 SQLite 确认已写入。演示数据为隔离副本。
- React 生产构建成功；Vitest 98 文件、1322 测试通过；须使用现有项目的体积预算警告（非阻断）。
- 桌面桥接端到端 5/5：描述保存、故障恢复和审查、人工交付退回及通过、定时任务独立验收、聊天续接、更新超时处理。该套测试使用真实 Go 服务、Chromium 测试页面和受控假 CLI，并非全部在原生 WebView 执行。
- Go `desktop`、看板 core、API/MCP、更新等应用包通过；全量测试中仅 `pkg/testx` 的三个 PostgreSQL/Redis 测试无法启动 Docker 容器（环境原因）。新增 probe 测试也单独通过。
- Linux amd64 两宿主已实际启动。MyGo Windows amd64 PE 与 macOS arm64 Mach-O 交叉编译通过，未使用真实 Windows/macOS 设备运行或测量。
- 未替换真实发行版、未实际安装升级、未验证真实账户或模型权限，未发布 Release。

## 建议

Linux 本次结果显示启动、空闲内存有明显优势；安装包几乎持平。保留实验分支和 Wails 对照构建，完成 macOS/Windows 实机验收（窗口、菜单/托盘、输入法、升级签名与替换、WebView profile、休眠恢复）及长时间运行测试后，再决定是否把 MyGo 设为主线默认。MyGo 仍为 beta；不能把本次 Linux 指标外推到其他平台。

## 混合原生界面（后续阶段）

主线桌面构建默认采用 MyGo。用 MyGo 的 `ui.View` 与 `ui.WebView` 在同一个窗口混合渲染：原生侧栏（项目列表、快速新建、右键项目设置、折叠）、原生 Agent 状态监控（定时状态更新、启停、当前任务/重试时间）、系统菜单/托盘。设置弹窗保留原有 React 组件（常规、语言、主题、连接、模板、Skill、关于及更新入口），由原生侧栏和系统菜单唤起；原生区域随弹窗同步遮罩、禁止导航和调度操作。看板、交付、聊天、定时任务与其他业务 UI 仍是原 React 页面。

仅在 MyGo 受信任内嵌页面启用 `slateNativeShell`。页面将最小的界面快照（路由、项目名、语言和主题、状态）通过同源 MyGo IPC 推送给 Go；所有原生交互通过类型化事件调用现有 React 路由、查询缓存或 API，不另设业务/认证接口。界面快照在主线程批处理且拒绝乱序更新，页面退出登录后清除快照。浏览器和 Wails 界面不变。MyGo 可用 `SLATE_DESKTOP_WEB_ONLY=1` 诊断兼容问题，恢复原 React 整体外框。

原生 UI 增加 MyGo 原生绘制/排版依赖；新版本的跨平台实际性能需重新测量，不沿用上文的数字。Windows/macOS 仍需实机输入法、托盘及更新替换验收。
