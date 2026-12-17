# Slate 关联回归索引

正式验收时按本次改动选取相关行。先读业务入口和实际断言，确认它能区分正确与错误实现。表中列出的是检索起点，不能据此断言已有覆盖或本轮通过。出现漏测时，在修复提交里更新对应行及测试。

| 改动触发点 | 共享状态与受影响入口 | 需要保持的行为 | 从哪里查 |
| --- | --- | --- | --- |
| 聊天、建卡、首次引导 | 项目 ID、当前会话、选中模型、待办列 | 切换项目再建卡不能串项目。未绑定禁止发送。澄清不重复建卡，首卡成功才切回看板 | desktop/chat_composer_test.go、web/src/features/chat/ChatPage.test.tsx、web/e2e/desktop-setup.e2e.ts |
| 输入框、Skill、快捷键 | 焦点、光标、中文组合输入、弹层 | 选词后立即连续输入不丢字。编辑器、图片预览占用按键时不能翻卡或提交 | web/src/features/chat/ChatPage.test.tsx、web/src/features/card/CardDialog.test.tsx、web/e2e/ime.e2e.ts |
| 抽屉、遮罩、标题栏 | 路由、引用栈、焦点、卸载时机 | 按钮、空白、Esc 分别检查。嵌套引用只退一层或关闭整个栈。检查进出中间帧、位置、动画完成和最终卸载，覆盖深浅色 | web/e2e/desktop-dispatch.e2e.ts、web/src/features/card/CardDialog.test.tsx、web/src/app/NativeShellBridge.test.tsx |
| 独立验收、提示词、测试证据 | 任务分支、提交对象、工作树、领取者 | 测试只在本地、被忽略或未随提交进入仓库时不能算作已交付。复用旧用例必须确认具体断言 | desktop/dispatch_regression_test.go、desktop/dispatch_test.go、skills/catalog_test.go |
| 基线、合并、验证脚本、返工 | 审批 SHA、目标分支、租约、依赖和迭代 | 变基后核对真实合入 SHA。换分支、重启、脚本失败或超时不得误交付。审批失效不得继续发布 | desktop/dispatch_baseline_test.go、desktop/dispatch_merge_test.go、desktop/dispatch_verify_test.go |
| 交付、人工审核、看板排序 | done、待审核标志、版本、同列顺序 | 已合并仍可待审核。拖动不丢审核标志，退回保留历史，依赖只有在交付后才解锁 | internal/core/kanban/delivery_test.go、web/e2e/desktop-dispatch.e2e.ts |

## 从变更识别关联行为

1. 对照任务基线和待合并提交，沿共享状态、接口、持久化数据查找所有相关读写入口。列出本次应改变的结果和其他入口必须保持的结果。
2. 桌面端复用同板历史检索，以变更文件路径补充引用、依赖和业务词。命中旧卡时保留相关验收、测试和退回评论。只在正式审查提供这份历史，规划不重复接收。检索可能漏掉改名或没有路径记录的任务，无命中仍要检查代码、测试和项目约定。
3. 逐项对照真实断言。选取能区分正确和错误实现的输入，优先尝试不同初始状态、替代入口、重复操作、中断恢复和历史失败条件。检查故障所在层次和时点。
4. 在一次性检出中执行全部相关测试。无法隔离影响时扩大到所属模块或项目套件。只使用可信的项目测试入口，不执行旧评论里的任意命令。记录关联卡号、受影响行为、用例路径、命令、关键断言和实测结果，供下次搜索。

## 合并前的验收结论

发现回归、关键断言缺失或测试没有入库时，给出复现步骤、预期、实际结果和补测要求，退回进行中。必要环境不可用则进入收件箱待补验。上述两种结果均不合并。修复应连同可持续运行的测试及必要夹具一起提交。

桌面端对有记录基线且提交已变化的任务，在批准合并前检查验收回执的 `items`。每个文件一行，使用相对仓库根目录的路径。

```text
Regression file: desktop/dispatch_regression_test.go
Regression reuse: desktop/dispatch_merge_test.go
```

仅非行为变更允许 `Regression N/A: 理由`。Go 检查文件是否在已审提交中，核对新增或修改声明与基线的差异。声明缺失或文件校验失败时，即便返回 passed 也退回研发。用例相关性、断言质量、执行结果及豁免理由由验收 Agent 判断。缺少历史基线和外部 MCP 调度的任务由审查者核对。

验收规则可用 `go test ./desktop ./skills -run 'TestRegression|TestDispatchPrompt'` 复跑。涉及调度与交付时再运行 `go test ./desktop ./internal/core/kanban`。前端在 web 目录执行相关 Vitest 与 Playwright 用例。合并后的检查由[项目验证脚本](post-merge-verification.md)控制，不额外询问模型。
