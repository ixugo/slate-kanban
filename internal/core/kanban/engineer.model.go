package kanban

import "time"

// 工程师的类型：全栈、前端、后端、UI 都负责研发，测试负责验收。看板里每个工程师就是一个并发名额：
// 有几个研发类工程师就最多同时做几张研发卡，有几个测试就最多同时审几张卡。
// 研发类的几种只是专长不同，领取规则完全一样，调度 agent 可以按专长选人。
const (
	// EngineerDev 全栈工程师，领取「进行中」这类 agent 取卡列的任务。
	EngineerDev = "dev"
	// EngineerFrontend 前端工程师，和全栈一样做研发。
	EngineerFrontend = "frontend"
	// EngineerBackend 后端工程师，和全栈一样做研发。
	EngineerBackend = "backend"
	// EngineerUI UI 工程师，和全栈一样做研发。
	EngineerUI = "ui"
	// EngineerReview 测试工程师，领取其他列（通常是「审查」）的任务。
	EngineerReview = "review"
)

// stageOf 返回一种工程师类型干哪个阶段的活：测试干审查阶段（EngineerReview），其余都干研发阶段（EngineerDev）。
func stageOf(kind string) string {
	if kind == EngineerReview {
		return EngineerReview
	}
	return EngineerDev
}

// Engineer 是一位工程师：一个名字、一个类型和一段角色提示词。
// 工程师独立于项目存在，由人在「培养」页创建和修改，不能删除；
// 项目通过团队（BoardEngineer）把已有的工程师招募进来，调度 agent 读到团队后，
// 按名额数量派子 agent，并把角色提示词连同任务原文交给子 agent。
type Engineer struct {
	RoleName string `gorm:"->;-:migration" json:"role_name,omitempty"`
	// ListByBoard projects board_team.id and nickname onto ID and Name.
	// RoleID identifies the reusable engineers row and is not stored on it.
	RoleID int64  `gorm:"->;-:migration" json:"role_id,omitempty"`
	ID     int64  `gorm:"primaryKey" json:"id"`
	Name   string `gorm:"column:name;size:30;notNull;default:'';comment:工程师名称" json:"name"`
	Kind   string `gorm:"column:kind;size:16;notNull;default:'dev';comment:类型，dev 全栈，frontend 前端，backend 后端，ui UI，review 测试" json:"kind"`
	Prompt string `gorm:"column:prompt;type:text;notNull;default:'';comment:角色提示词，调度 agent 派子 agent 时使用" json:"prompt"`
	Avatar string `gorm:"column:avatar;size:32;notNull;default:'';comment:头像的随机种子，网页按它画头像；空表示用工程师编号" json:"avatar"`
	// Shelved 为真表示被雪藏：只是在所有列表里排到最后，其余行为和没雪藏一样。
	Shelved   bool      `gorm:"column:shelved;notNull;default:false;comment:是否被雪藏，雪藏的工程师排在列表最后" json:"shelved"`
	CreatedAt time.Time `gorm:"column:created_at;notNull;default:CURRENT_TIMESTAMP;comment:创建时间" json:"-"`
	UpdatedAt time.Time `gorm:"column:updated_at;notNull;default:CURRENT_TIMESTAMP;comment:更新时间" json:"-"`
}

// TableName 指定表名，这是 GORM 约定的方法。
func (*Engineer) TableName() string {
	return "engineers"
}

// BoardEngineer 是项目团队里的一个成员：把一位工程师绑定到一个看板。
// 同一位工程师可以同时在多个项目的团队里，在项目里只能被招募或解绑，不能修改。
type BoardEngineer struct {
	ID         int64     `gorm:"primaryKey" json:"-"`
	BoardID    int64     `gorm:"column:board_id;notNull;index:idx_board_team_board;comment:所属看板" json:"-"`
	EngineerID int64     `gorm:"column:engineer_id;notNull;index:idx_board_team_engineer;comment:岗位ID" json:"-"`
	Nickname   string    `gorm:"column:nickname;size:30;notNull;default:''" json:"-"`
	UpdatedAt  time.Time `gorm:"column:updated_at;notNull;default:'1970-01-01 00:00:00'" json:"-"`
	Sort       int64     `gorm:"column:sort;notNull;default:0;comment:在团队里的顺序，越小越靠前" json:"-"`
	CreatedAt  time.Time `gorm:"column:created_at;notNull;default:CURRENT_TIMESTAMP;comment:招募时间" json:"-"`
}

// TableName 指定表名，这是 GORM 约定的方法。
func (*BoardEngineer) TableName() string {
	return "board_team"
}

// EngineerInput 是培养一位新工程师的入参。
type EngineerInput struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Prompt string `json:"prompt"`
	// Avatar 是头像的随机种子：留空由服务端随机生成。
	Avatar string `json:"avatar"`
}

// UpdateEngineerInput 是修改工程师的入参，指针字段为 nil 表示不修改。
// 没有删除入口：不再需要的工程师用 Shelved 雪藏。
type UpdateEngineerInput struct {
	Name    *string `json:"name"`
	Kind    *string `json:"kind"`
	Prompt  *string `json:"prompt"`
	Avatar  *string `json:"avatar"`
	Shelved *bool   `json:"shelved"`
}
