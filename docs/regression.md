# Slate 关联回归索引

研发和审查按本次改动选取相关行。先读业务入口和实际断言，确认它能区分正确与错误实现。表中列出的是检索起点，不能据此断言已有覆盖或本轮通过。出现漏测时，在修复提交里更新对应行及测试。

| 改动触发点 | 共享状态与受影响入口 | 需要保持的行为 | 从哪里查 |
| --- | --- | --- | --- |
| 聊天、建卡、首次引导 | 项目 ID、当前会话、选中模型、待办列 | 切换项目再建卡不能串项目。未绑定禁止发送。澄清不重复建卡，首卡成功才切回看板 | desktop/chat_composer_test.go、web/src/features/chat/ChatPage.test.tsx、web/e2e/desktop-setup.e2e.ts |
| 输入框、Skill、快捷键 | 焦点、光标、中文组合输入、弹层 | 选词后立即连续输入不丢字。编辑器、图片预览占用按键时不能翻卡或提交 | web/src/features/chat/ChatPage.test.tsx、web/src/features/card/CardDialog.test.tsx、web/e2e/ime.e2e.ts |
| 抽屉、遮罩、标题栏 | 路由、引用栈、焦点、卸载时机 | 按钮、空白、Esc 分别检查。嵌套引用只退一层或关闭整个栈。检查进出中间帧、位置、动画完成和最终卸载，覆盖深浅色 | web/e2e/desktop-dispatch.e2e.ts、web/src/features/card/CardDialog.test.tsx、web/src/app/NativeShellBridge.test.tsx |
| 研发交接、提示词、测试证据 | 任务分支、提交对象、工作树、领取者 | 测试只在本地、被忽略或未随提交进入仓库时不能算作已交付。复用旧用例必须确认具体断言 | desktop/dispatch_regression_test.go、desktop/dispatch_test.go、skills/catalog_test.go |
| 基线、合并、验证脚本、返工 | 审批 SHA、目标分支、租约、依赖和迭代 | 变基后核对真实合入 SHA。换分支、重启、脚本失败或超时不得误交付。审批失效不得继续发布 | desktop/dispatch_baseline_test.go、desktop/dispatch_merge_test.go、desktop/dispatch_verify_test.go |
| 交付、人工审核、看板排序 | done、待审核标志、版本、同列顺序 | 已合并仍可待审核。拖动不丢审核标志，退回保留历史，依赖只有在交付后才解锁 | internal/core/kanban/delivery_test.go、web/e2e/desktop-dispatch.e2e.ts |

## 从退回原因推导用例

每条回归记录写清业务动作、要保持的旧行为、最容易隐藏缺陷的默认值、替代数据、观测层、实际断言、复跑命令和触发条件。先复现原缺陷，修后同时检查旧行为与新行为。无法复现的现象和缺少条件的场景分开记录。

例如全屏预览涉及窗口几何、显示器安全区域和系统合成。居中最小窗口无法区分“恢复原值”和“重置默认值”。先移动并放大，分别用按钮和 Esc 退出，比较进出前后坐标与尺寸。宽屏素材自带黑边可能掩盖遮挡，改用方形素材，对比有缺口内屏和普通外屏。若异常只持续一帧，窗口内部截图无法证明桌面合成正常，应逐帧检查系统录屏。这个示例用于解释设计方法，不代表 Slate 已验证其他应用。

## 交接与复跑

桌面执行器接收结构化代码交付时，在测试证据段逐行检查以下声明。路径为仓库根目录相对路径，使用正斜杠，不加反引号。

```text
Regression file: desktop/dispatch_regression_test.go
Regression reuse: desktop/dispatch_merge_test.go
```

新增或修改的用例、脚本和必要夹具各写一行。复用时另写具体场景和断言。仅非行为变更可用 `Regression N/A: 理由`。Go 从任务提交读取文件，校验新增或修改声明相对任务基线确有差异。旧的非结构化回执和外部 MCP 客户端由审查者核对。文件存在无法证明测试有效，审查者要在干净检出中复跑，必要硬件不可用时标记待补验。不要提交测试账号、密钥、大型录屏或构建产物。

本次交接规则可用 `go test ./desktop ./skills -run 'TestRegression|TestDispatchPrompt'` 复跑。涉及调度与交付时再运行 `go test ./desktop ./internal/core/kanban`。前端在 web 目录执行相关 Vitest 与 Playwright 用例。合并后的检查由[项目验证脚本](post-merge-verification.md)控制，不额外询问模型。
