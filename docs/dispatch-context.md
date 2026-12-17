# Slate 调度与上下文恢复

## 桌面端

桌面调度通过 Go Core 领取、续租、交接和写入结果，直接调用本机 Git 创建现场和提交，调用随包提供的 integrate.py 完成隔离集成、加锁与发布。正常流程无须让模型执行 checkout 或合并。规划、实现、独立技术审查和冲突修复仍可使用本机工具。详见[桌面调度说明](../desktop/README.md#任务分支和交付)。

首次建立任务现场时，从最新的用户评论、任务描述、列说明、项目说明依次找单独一行的 `基础分支：xiexu/dev1` 或 `slate-base: xiexu/dev1`。随后检查仓库本地 `slate.baseBranch`，最后使用登记目录当前检出的本地分支。只使用已提交内容。保存任务分支、target_branch 和完整 base_sha。已绑定的现场沿用原记录，缺少可信目标时暂停合并。主工作区换分支时不会强行切回，恢复原分支后可用任务评论唤醒重试。

技术审查通过后先合入，按[合并后验证策略](post-merge-verification.md)执行项目脚本或记录跳过原因，满足条件后移入交付列并解锁依赖。此时 done 和 pending_acceptance 同时为真。人工审核通过清除待审核标记并记录 delivery_approved 和审核结论，不重复移列或合并。退回时保留已合入的代码、历史评论和合并凭据，在同一卡上开启新的修正迭代。

## MCP 客户端

1. 每个新会话完整读取 slate://skills/slate-kanban。定位项目时可给 list_boards 传 summary=true。旧客户端未启用增量时继续收到兼容结构。
2. 首次给 get_board、领取或 get_card 传 delta=true，保存完整快照及 context_cursor。领取已返回任务上下文，无须再查。按事件唤醒，分别保留每个对象最后成功应用的游标。事件消费进度和对象游标彼此独立。
3. 将 context_cursor 传回对应对象。reset=true 时用全量结果替换快照。否则仅覆盖返回字段，null 表示移除。unchanged=true 时仍应用实时状态。columns_patch、engineers_patch、rules_patch 先按 ID 替换或增加 upsert 中的行，再严格按 ids 保留并排序。缺行或应用失败时弃用该快照并重新全读。
4. comments_added 追加到旧列表。replace_comments=true 时用 comments 完整替换。仅需单条证据时给 get_card 传 comment_id，顺序分页用 after_id 和 comment_limit。单靠追加查询无法发现删除。评论变化不一定改变任务 version。
5. 可用 compact=true 精简支持该参数的写回执，move_card 可带任务游标接收差量。应用回执不能跳过用户事件。交接使用 version 和 human_digest 防止使用过期需求，续租使用 renew_only 及原工程师编号。权限、租约和发布条件仍需实时检查。
6. 每个 MCP 实例仅保留最近 64 个快照的摘要，按身份与对象隔离。未命中会全量恢复。上下文压缩、事件缺口或重启导致本地状态不完整时主动丢弃游标，再用 delta=true 读取。服务端仍从当前授权数据生成差量，减少传输并不意味着数据库读取同比减少。
