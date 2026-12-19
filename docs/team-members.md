# 岗位与项目成员

定向岗位培养管理全局岗位。每次招募保存后，项目获得一个独立的并发名额。允许跨项目重用花名，同一项目忽略首尾空格和大小写判重。项目成员不设人数上限，按岗位类型分组显示。

| 数据 | 主键 | 用途 |
| --- | --- | --- |
| `engineers` | 岗位 ID | 岗位名称、类型、提示词、头像、雪藏状态。桌面端用岗位 ID 读取本地 Agent、模型和 effort 配置 |
| `board_team` | 自增成员 ID | `board_id` 所属项目、`engineer_id` 对应岗位、`nickname` 花名、`created_at`、`updated_at` 和原有排序字段 `sort` |

团队查询连接两张表。团队响应里的 `id` 和 `name` 是成员 ID 和花名，`role_id` 和 `role_name` 指向岗位。岗位名册接口的 `id` 仍为岗位 ID。更新岗位后，所有使用它的成员在下次读取时获得最新设置，花名保持不变。

- 招募调用 `POST /boards/{board_id}/team`，请求体为 `{"engineer_id":1,"nickname":"Avery"}`。随机命名只填入草稿，保存才发送请求。
- 解绑调用 `DELETE /boards/{board_id}/team/{member_id}`。任务绑定、领取和调度以成员 ID 为准，解绑不会删除岗位或同岗位的其他成员。
- 全新桌面安装只创建全栈、测试两个岗位。内置模板创建项目后默认招募 Tom 和 Jerry。自定义项目模板保留配置的团队。
- 旧数据库升级时，按看板和原岗位 ID 将任务的绑定、领取分别映射到现有成员主键。原岗位名成为初始花名。重启不会再次转换，已有团队不缩编。

回归测试覆盖重复招募、旧库迁移、不同项目共享岗位并发领取、岗位修改、单人解绑和新手引导。核心用例见 `TestNamedHiresShareRoleButNotClaims`、`TestMigrateRoleReferencesPerProject`、`TestGlobalDispatchKeepsOneWorkerPerEngineer` 和 `web/e2e/desktop-setup.e2e.ts`。
