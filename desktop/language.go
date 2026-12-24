package desktop

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"slate-kanban/internal/app"
	"slate-kanban/internal/core/kanban"
)

type desktopText struct {
	window, minimise                                                                                                                     string
	navigate, show, boards, agents, quit                                                                                                 string
	empty, unavailable, startup, inUse, confirm                                                                                          string
	listenUnavailable                                                                                                                    string
	edit, undo, redo, cut, copy, paste, selectAll                                                                                        string
	about, settings, hide, hideOthers, showAll                                                                                           string
	dispatchNode, dispatchBlocked, dispatchCanceled, dispatchSession, dispatchWorktree                                                   string
	dispatchConnection, dispatchContinueLimit, dispatchReviewRejected                                                                    string
	dispatchChildCleanup, dispatchCompletionStalled, dispatchTerminalUnconfirmed                                                         string
	dispatchMCPTimeout, dispatchNativeResultMissing, dispatchReceiptObservationLimit, dispatchFeedbackUnconfirmed, dispatchFeedbackRetry string
	dispatchOutputPipes                                                                                                                  string

	dispatchOutputLanguage, dispatchProjectPath                                                                              string
	dispatchInterrupted, dispatchUndelivered, dispatchCommit, dispatchTaskItems, dispatchSuperseded, dispatchHandoffRejected string

	dispatchMerged, dispatchMergeBlocked, dispatchMergeConflict string
}

var desktopTexts = map[string]desktopText{
	"en": {
		dispatchMCPTimeout:              "The local MCP result validation timed out or was interrupted. No result was handed off and no automatic model retry was scheduled; the existing work is preserved.",
		dispatchChildCleanup:            "Slate cleaned %d verified isolated child process(es) retaining pipes after the CLI had exited. No test or delivery evidence was changed.",
		dispatchCompletionStalled:       "The CLI did not exit normally after the MCP receipt was accepted. The staged result was not handed off; no automatic model retry was scheduled.",
		dispatchNativeResultMissing:     "The CLI exited without handing off. No accepted MCP receipt was received. At most one recovery of the same established native session is allowed; no further automatic model retry.",
		dispatchFeedbackRetry:           "New review feedback arrived after safe native exit. Old receipt is not a handoff; scheduling one focused recovery under a new lease.",
		dispatchFeedbackUnconfirmed:     "Review feedback could not be rechecked safely. Prior review records are for reference only; no handoff was made. Wait for new instructions.",
		dispatchOutputPipes:             "The CLI exited but its output pipes could not be drained. Descendant completion could not be confirmed; any accepted receipt is retained locally without handoff or automatic retry.",
		dispatchReceiptObservationLimit: "The receipt exceeds the safe verdict observation limit. No handoff or receipt-only correction is allowed; fresh independent verification is required.",
		dispatchTerminalUnconfirmed:     "The accepted MCP receipt lacks a confirmed successful CLI exit for this session. The staged result was not handed off; no automatic model retry was scheduled.",
		window:                          "Window", minimise: "Minimize",
		navigate: "Navigate", show: "Show Slate", boards: "Boards", agents: "Agent Setup", quit: "Quit Slate",
		empty: "No recent cards", unavailable: "Recent cards unavailable", startup: "Slate could not start. Check its configuration and try again.",
		inUse: "Slate is already using this configuration. Quit the running server or desktop app, then open Slate again.", confirm: "OK",
		listenUnavailable: "Slate could not listen on %s. Check the listening address and port in config.toml. If the port is in use, quit the program using it before reopening Slate.",
		edit:              "Edit", undo: "Undo", redo: "Redo", cut: "Cut", copy: "Copy", paste: "Paste", selectAll: "Select All",
		about: "About Slate", settings: "Settings…", hide: "Hide Slate", hideOthers: "Hide Others", showAll: "Show All",
		dispatchNode:          "The desktop agent launcher could not find Node.js. Install Node.js or make it available to Slate, then retry dispatch.",
		dispatchConnection:    "The agent CLI could not complete the request. Dispatch has stopped; check the execution terminal and CLI network/account configuration. Host failures are retried with a delay.",
		dispatchBlocked:       "Agent blocked. Dispatch paused without handoff.",
		dispatchContinueLimit: "Automatic continuations exhausted (%d/%d). Existing work is preserved; resolve the remaining step below before resuming.",
		dispatchCanceled:      "Execution canceled. No handoff was made. Changes in the task worktree are preserved.",
		dispatchSession:       "Slate could not prepare the local task session. Check write access to the Slate configuration directory, then retry dispatch.",
		dispatchWorktree:      "Slate could not prepare the task worktree. Check the board's Git project path, task branch and worktree changes before retrying dispatch.",

		dispatchOutputLanguage:  "English",
		dispatchReviewRejected:  "Desktop could not record the review result: %s. The review was not confirmed; dispatch is paused until the issue or card is corrected.",
		dispatchProjectPath:     "Desktop dispatch needs this board's absolute local project path.",
		dispatchInterrupted:     "Fault: the agent ended without a confirmed result, so the task was not handed off and its column did not change. Changes it left in the task worktree are kept and saved as a WIP commit when development resumes. Dispatch is paused for this task until it changes, for example with a comment from a person.",
		dispatchUndelivered:     "The agent reported completion, but the desktop could not confirm a handoff: no new commit for a code task, the worktree changed, or required task items are still unchecked. The task stays in In Progress; finish the work, then hand off again.",
		dispatchHandoffRejected: "Desktop could not hand off the ready result: %s. Work is preserved; the card stays In Progress until the missing evidence or input is corrected.",
		dispatchCommit:          "Commit: `%s`.", dispatchTaskItems: "Task items",
		dispatchSuperseded: "The task changed while the agent was running, so this result was not handed off. Work already done is kept in the task worktree, and the task will run again with the latest content.",

		dispatchMerged:        "Slate desktop integrated the reviewed commits into the project's current branch.",
		dispatchMergeBlocked:  "Slate desktop could not integrate the approved branch:\n\n```\n%s\n```\n\nThe review result is kept and the card stays in Review. Fix the cause, then add a comment on the card to try the integration again.",
		dispatchMergeConflict: "The approved branch conflicts with the project's current branch `%s`. The card returns to In Progress. Rebase the task branch onto commit `%s`, resolve the conflicts, run the checks and commit. The result is reviewed again before it is integrated.",
	},
	"zh-CN": {
		dispatchMCPTimeout:              "本地 MCP 回执校验超时或中断。本次没有交接，也不会自动重新调用模型；现有工作成果已保留。",
		dispatchChildCleanup:            "宿主已退出，Slate 清理了本次仍占用管道的 %d 个已验证隔离子进程；未更改测试或交付证据。",
		dispatchCompletionStalled:       "MCP 已接受回执，但宿主未成功退出。本次回执未交接，不会自动重新调用模型。",
		dispatchNativeResultMissing:     "宿主已退出，但没有收到已接受的 MCP 回执，本次不交接。仅允许对已有同一原生会话恢复一次，不再自动重试模型。",
		dispatchFeedbackRetry:           "审查期间新增反馈，原会话已安全结束，旧回执未交接；将使用新租约定向恢复一次。",
		dispatchFeedbackUnconfirmed:     "审查期间新增反馈未能安全复核，已有审查记录仅供核对，本次未交接，等待新的处理指令。",
		dispatchOutputPipes:             "宿主已退出，但输出管道未能排空，无法确认遗留子进程已结束。已接受的回执保留在本地，本次不交接、不自动重试。",
		dispatchReceiptObservationLimit: "回执超过安全判决观察上限。本次不交接、不进行仅格式纠正；必须重新独立核验。",
		dispatchTerminalUnconfirmed:     "MCP 已接受回执，但没有本次会话的成功宿主退出确认。本次回执未交接，不会自动重新调用模型。",
		window:                          "窗口", minimise: "最小化",
		navigate: "导航", show: "显示 Slate", boards: "看板", agents: "接入 Agent", quit: "退出 Slate",
		empty: "暂无最近任务", unavailable: "无法读取最近任务", startup: "Slate 无法启动。请检查配置后重试。",
		inUse: "已有 Slate 进程在使用此配置。请退出运行中的服务端或桌面应用，再打开 Slate。", confirm: "确定",
		listenUnavailable: "Slate 无法监听 %s。请检查 config.toml 中的监听地址和端口。如果端口已被占用，请退出占用该端口的程序，再打开 Slate。",
		edit:              "编辑", undo: "撤销", redo: "重做", cut: "剪切", copy: "复制", paste: "粘贴", selectAll: "全选",
		about: "关于 Slate", settings: "设置…", hide: "隐藏 Slate", hideOthers: "隐藏其他", showAll: "显示全部",
		dispatchNode:          "桌面 Agent 启动时找不到 Node.js。请安装 Node.js 或让 Slate 能找到它，再重试派发。",
		dispatchConnection:    "Agent 命令行未能完成请求，已暂停本次派发。请查看执行终端并检查 CLI 的网络及账号配置；宿主故障将按退避间隔重试。",
		dispatchBlocked:       "Agent 执行受阻，未交接。派发已暂停，任务更新后继续。",
		dispatchContinueLimit: "自动继续次数已用尽（%d/%d）。现有成果已保留，请处理下方剩余步骤后恢复。",
		dispatchCanceled:      "本次执行已取消，未交接。任务工作树中的改动已保留。",
		dispatchSession:       "Slate 无法准备本地任务会话。请检查 Slate 配置目录的写入权限，再重试派发。",
		dispatchWorktree:      "Slate 无法准备任务工作树。请检查看板的 Git 项目路径、任务分支和工作树改动，再重试派发。",

		dispatchOutputLanguage:  "Simplified Chinese (简体中文)",
		dispatchReviewRejected:  "桌面端未能保存本次审查结果：%s。审查交接未确认，任务暂停派发，修正故障或任务后再继续。",
		dispatchProjectPath:     "桌面派发需要此看板配置本地项目的绝对路径。",
		dispatchInterrupted:     "故障：Agent 结束时没有给出可确认的结果，任务没有交接，所在列也没有变化。它留在任务工作树里的改动会保留，下次研发开始时存成 WIP 提交再续做。这张任务暂停派发，等有新变化（例如人留一条评论）后再继续。",
		dispatchUndelivered:     "Agent 声称已交付，但桌面端无法确认交接：代码任务没有新提交、工作树有改动，或任务项未全部勾选完成。任务留在进行中，请做完后再交接。",
		dispatchHandoffRejected: "桌面端拒绝本次交审：%s。已保存研发成果，任务留在进行中，补齐证据或更正后继续。",
		dispatchCommit:          "提交：`%s`。", dispatchTaskItems: "任务项",
		dispatchSuperseded: "Agent 执行期间任务内容有变化，本次结果没有交接。已完成的改动保留在任务工作树里，任务会按最新内容重新执行。",

		dispatchMerged:        "Slate 桌面端已把审查通过的提交合入项目当前分支。",
		dispatchMergeBlocked:  "Slate 桌面端无法合并已审查通过的分支：\n\n```\n%s\n```\n\n审查结论已保留，任务停在审查列。处理好原因后，在卡片下留一条评论即可重试合并。",
		dispatchMergeConflict: "已审查通过的分支与项目当前分支 `%s` 有冲突，任务退回「进行中」。请把任务分支变基到提交 `%s`，解决冲突、运行检查并提交。结果会重新审查，再合并。",
	},
	"zh-TW": {
		dispatchMCPTimeout:              "本地 MCP 回執校驗逾時或中斷。本次未交接，也不會自動重新呼叫模型；現有成果已保留。",
		dispatchChildCleanup:            "宿主已退出，Slate 清理了本次仍占用管道的 %d 個已驗證隔離子程序；未修改測試或交付證據。",
		dispatchCompletionStalled:       "MCP 已接受回執，但宿主未成功退出。本次回執未交接，不會自動重新呼叫模型。",
		dispatchNativeResultMissing:     "宿主已退出，但沒有收到已接受的 MCP 回執，本次不交接。僅允許對已有同一原生會話恢復一次，不再自動重試模型。",
		dispatchFeedbackRetry:           "審查期間新增回饋，原會話已安全結束，舊回執未交接；將使用新租約定向恢復一次。",
		dispatchFeedbackUnconfirmed:     "審查期間新增回饋未能安全複核，已有審查記錄僅供核對，本次未交接，等待新的處理指令。",
		dispatchOutputPipes:             "宿主已退出，但輸出管道未能排空，無法確認遺留子程序已結束。已接受的回執保留在本地，本次不交接、不自動重試。",
		dispatchReceiptObservationLimit: "回執超過安全判決觀察上限。本次不交接、不進行僅格式更正；必須重新獨立核驗。",
		dispatchTerminalUnconfirmed:     "MCP 已接受回執，但沒有本次會話的成功宿主退出確認。本次回執未交接，不會自動重新呼叫模型。",
		window:                          "視窗", minimise: "縮到最小",
		navigate: "導覽", show: "顯示 Slate", boards: "看板", agents: "連接 Agent", quit: "結束 Slate",
		empty: "目前沒有最近任務", unavailable: "無法讀取最近任務", startup: "Slate 無法啟動。請檢查設定後再試一次。",
		inUse: "已有 Slate 程序正在使用此設定。請結束執行中的伺服器或桌面應用程式，再開啟 Slate。", confirm: "確定",
		listenUnavailable: "Slate 無法監聽 %s。請檢查 config.toml 中的監聽位址和連接埠。如果連接埠已被占用，請結束占用該連接埠的程式，再開啟 Slate。",
		edit:              "編輯", undo: "復原", redo: "重做", cut: "剪下", copy: "複製", paste: "貼上", selectAll: "全選",
		about: "關於 Slate", settings: "設定…", hide: "隱藏 Slate", hideOthers: "隱藏其他", showAll: "顯示全部",
		dispatchNode:          "桌面 Agent 啟動時找不到 Node.js。請安裝 Node.js 或讓 Slate 能找到它，再重試派發。",
		dispatchConnection:    "Agent 命令列未能完成請求，已暫停本次派發。請查看執行終端並檢查 CLI 的網路及帳號設定；宿主故障將按退避間隔重試。",
		dispatchBlocked:       "Agent 執行受阻，未交接。派發已暫停，任務更新後繼續。",
		dispatchContinueLimit: "自動繼續次數已用盡（%d/%d）。現有成果已保留，請處理下方剩餘步驟後恢復。",
		dispatchCanceled:      "本次執行已取消，未交接。任務工作樹中的變更已保留。",
		dispatchSession:       "Slate 無法準備本機任務工作階段。請檢查 Slate 設定目錄的寫入權限，再重試派發。",
		dispatchWorktree:      "Slate 無法準備任務工作樹。請檢查看板的 Git 專案路徑、任務分支和工作樹變更，再重試派發。",

		dispatchOutputLanguage:  "Traditional Chinese (繁體中文)",
		dispatchReviewRejected:  "桌面端未能儲存本次審查結果：%s。審查交接未確認，任務暫停派發，修正故障或任務後再繼續。",
		dispatchProjectPath:     "桌面派發需要此看板設定本機專案的絕對路徑。",
		dispatchInterrupted:     "故障：Agent 結束時沒有給出可確認的結果，任務沒有交接，所在列也沒有變化。它留在任務工作樹裡的改動會保留，下次研發開始時存成 WIP 提交再續做。這張任務暫停派發，等有新變化（例如人留一則評論）後再繼續。",
		dispatchUndelivered:     "Agent 聲稱已交付，但桌面端無法確認交接：程式碼任務沒有新提交、工作樹有改動，或任務項未全部勾選完成。任務留在進行中，請做完後再交接。",
		dispatchHandoffRejected: "桌面端拒絕本次交審：%s。已保存研發成果，任務留在進行中，補齊證據或更正後繼續。",
		dispatchCommit:          "提交：`%s`。", dispatchTaskItems: "任務項",
		dispatchSuperseded: "Agent 執行期間任務內容有變化，本次結果沒有交接。已完成的改動保留在任務工作樹裡，任務會依最新內容重新執行。",

		dispatchMerged:        "Slate 桌面端已將審查通過的提交合入專案目前分支。",
		dispatchMergeBlocked:  "Slate 桌面端無法合併已審查通過的分支：\n\n```\n%s\n```\n\n審查結論已保留，任務停在審查列。處理好原因後，在卡片下留一則評論即可重試合併。",
		dispatchMergeConflict: "已審查通過的分支與專案目前分支 `%s` 有衝突，任務退回「進行中」。請把任務分支變基到提交 `%s`，解決衝突、執行檢查並提交。結果會重新審查，再合併。",
	},
	"ja": {
		dispatchMCPTimeout:              "ローカル MCP の結果検証がタイムアウトまたは中断されました。引き継ぎやモデルの自動再試行は行わず、作業結果は保持されています。",
		dispatchChildCleanup:            "CLI の終了後にパイプを保持していた検証済み隔離子プロセス %d 個を終了しました。テスト・引き継ぎ証拠は変更していません。",
		dispatchCompletionStalled:       "MCP 回答は受理されましたが CLI は正常終了しませんでした。引き継ぎやモデルの自動再試行は行いません。",
		dispatchNativeResultMissing:     "CLI は終了しましたが、受理済み MCP 回答がありません。引き継ぎは行いません。同じ既存セッションの再開は最大 1 回のみ許可されます。",
		dispatchFeedbackRetry:           "新しいレビュー指示を受信し、旧セッションは安全に終了しました。新しいリースで対象を限定して一度だけ再確認します。",
		dispatchFeedbackUnconfirmed:     "追加されたレビュー指示を安全に再確認できませんでした。既存のレビュー記録は確認用であり、引き継ぎは行われません。新しい指示を待ちます。",
		dispatchOutputPipes:             "CLI は終了しましたが出力パイプを排出できず、子プロセスの終了を確認できません。受理済み回答はローカルに保持し、引き継ぎや自動再試行は行いません。",
		dispatchReceiptObservationLimit: "回答が安全な判定確認の上限を超えました。引き継ぎや形式だけの修正は行わず、改めて独立した検証が必要です。",
		dispatchTerminalUnconfirmed:     "MCP 回答は受理されましたが、このセッションの正常な CLI 終了を確認できません。引き継ぎやモデルの自動再試行は行いません。",
		window:                          "ウインドウ", minimise: "しまう",
		navigate: "移動", show: "Slate を表示", boards: "ボード", agents: "エージェント設定", quit: "Slate を終了",
		empty: "最近のカードはありません", unavailable: "最近のカードを読み込めません", startup: "Slate を起動できませんでした。設定を確認してからやり直してください。",
		inUse: "この設定は別の Slate で使用中です。実行中のサーバーまたはデスクトップアプリを終了し、Slate を開き直してください。", confirm: "OK",
		listenUnavailable: "Slate は %s で待ち受けできませんでした。config.toml の待ち受けアドレスとポートを確認してください。ポートが使用中の場合は、そのアプリを終了してから Slate を開き直してください。",
		edit:              "編集", undo: "取り消す", redo: "やり直す", cut: "切り取り", copy: "コピー", paste: "貼り付け", selectAll: "すべてを選択",
		about: "Slate について", settings: "設定…", hide: "Slate を隠す", hideOthers: "ほかを隠す", showAll: "すべてを表示",
		dispatchNode:          "デスクトップエージェントの起動時に Node.js が見つかりません。Node.js をインストールするか、Slate が見つけられるようにしてから再試行してください。",
		dispatchConnection:    "エージェント CLI がリクエストを完了できませんでした。実行ターミナルと CLI のネットワーク・アカウント設定を確認してください。ホスト障害時は間隔を空けて再試行します。",
		dispatchBlocked:       "エージェントが作業を続行できず、引き継ぎを保留しました。",
		dispatchContinueLimit: "自動継続の上限に達しました（%d/%d）。成果は保持されています。以下の残作業を確認して再開してください。",
		dispatchCanceled:      "実行をキャンセルしました。引き継ぎは行わず、作業ツリーの変更を保持しました。",
		dispatchSession:       "Slate はローカルのタスクセッションを準備できませんでした。設定ディレクトリの書き込み権限を確認してから再試行してください。",
		dispatchWorktree:      "Slate はタスクの作業ツリーを準備できませんでした。ボードの Git プロジェクトパス、タスクブランチ、作業ツリーの変更を確認してから再試行してください。",

		dispatchOutputLanguage:  "Japanese (日本語)",
		dispatchReviewRejected:  "デスクトップは審査結果を保存できませんでした：%s。審査の引き継ぎは未確認です。問題を修正するまで割り当てを停止します。",
		dispatchProjectPath:     "デスクトップからタスクを割り当てるには、ボードのローカルプロジェクトの絶対パスが必要です。",
		dispatchInterrupted:     "障害：エージェントは確認できる結果を返さずに終了したため、タスクは引き継がれず、列も変わっていません。作業ツリーに残った変更は保持され、次の開発開始時に WIP コミットとして保存されます。このタスクにコメントなどの変更があるまで割り当てを停止します。",
		dispatchUndelivered:     "エージェントは完了を報告しましたが、デスクトップは引き継ぎを確認できませんでした。コードタスクに新しいコミットがない、作業ツリーが変わった、またはタスク項目が未チェックのままです。タスクは進行中のままです。仕上げてから再度引き継いでください。",
		dispatchHandoffRejected: "デスクトップは引き継ぎを拒否しました：%s。成果は保存され、証拠を補うか修正するまでタスクは進行中です。",
		dispatchCommit:          "コミット：`%s`。", dispatchTaskItems: "タスク項目",
		dispatchSuperseded: "エージェントの実行中にタスクが変更されたため、今回の結果は引き継ぎませんでした。完了済みの変更はタスクのワークツリーに残り、最新の内容で再実行されます。",

		dispatchMerged:        "Slate デスクトップが、レビュー済みのコミットをプロジェクトの現在のブランチに統合しました。",
		dispatchMergeBlocked:  "Slate デスクトップは承認済みのブランチを統合できませんでした：\n\n```\n%s\n```\n\nレビュー結果は保持され、カードはレビューに残ります。原因を解消してから、カードにコメントを追加すると統合を再試行します。",
		dispatchMergeConflict: "承認済みのブランチがプロジェクトの現在のブランチ `%s` と競合しています。カードは進行中に戻ります。タスクブランチをコミット `%s` にリベースし、競合を解消してチェックを実行し、コミットしてください。結果は再度レビューされてから統合されます。",
	},
}

func (t desktopText) startupMessage(err error) string {
	if errors.Is(err, app.ErrConfigInUse) {
		return t.inUse
	}
	if listenErr, ok := errors.AsType[*net.OpError](err); ok && listenErr.Op == "listen" && listenErr.Addr != nil {
		return fmt.Sprintf(t.listenUnavailable, listenErr.Addr)
	}
	return t.startup
}

func preferredLanguage(candidates []string) string {
	for _, tag := range candidates {
		tag, _, _ = strings.Cut(tag, ".")
		tag = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"))
		base, _, _ := strings.Cut(tag, "-")
		switch base {
		case "en", "zh", "ja":
			return kanban.NormalizeLocale(tag)
		}
	}
	return "en"
}

// desktopLanguage 跟随 WebView 已有的界面语言，并保存原生菜单的最后一次选择，
// 这样下次启动失败时，原生提示也能用上次的语言。
type desktopLanguage struct {
	file    string
	path    string
	current atomic.Pointer[string]
	changed chan struct{}
}

func newDesktopLanguage(dir string) *desktopLanguage {
	lang := &desktopLanguage{path: "/.slate-desktop/" + rand.Text(), changed: make(chan struct{}, 1)}
	if dir != "" {
		lang.file = filepath.Join(dir, "desktop-language")
	}
	saved, _ := os.ReadFile(lang.file)
	code := strings.TrimSpace(string(saved))
	if _, ok := desktopTexts[code]; !ok {
		code = preferredLanguage(systemLanguages())
	}
	lang.current.Store(new(code))
	return lang
}

func (l *desktopLanguage) text() desktopText {
	return desktopTexts[*l.current.Load()]
}

// script runs only in the native window on the configured Slate origin.
// It observes the same language that React has already chosen and applied to HTML.
func (l *desktopLanguage) script(origin string) string {
	return fmt.Sprintf(`(() => {
		if (location.origin !== %q) return;
		let last;
		let requests = Promise.resolve();
		const send = () => {
			const language = document.documentElement.lang;
			if (!language || language === last) return;
			last = language;
			requests = requests.then(() => fetch(%q, {
				method: 'POST', body: language, keepalive: true
			})).catch(() => {});
		};
		new MutationObserver(send).observe(document.documentElement, {attributeFilter: ['lang']});
		send();
	})()`, origin, l.path)
}

// wrap installs a desktop-only endpoint. The random path is sent only to the
// native WebView, and same-origin requests alone may update the locale.
func (l *desktopLanguage) wrap(origin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != l.path {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Origin") != origin {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 12))
		code := string(raw)
		if _, ok := desktopTexts[code]; err != nil || !ok {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}

		if code != *l.current.Swap(new(code)) {
			if err := os.WriteFile(l.file, raw, 0o600); err != nil {
				slog.Warn("保存桌面语言失败", "err", err)
			}
			select {
			case l.changed <- struct{}{}:
			default:
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
