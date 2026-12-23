package mcpapi

import "slate-kanban/internal/core/kanban"

// Explicit MCP fields keep REST presentation state and automation out of
// snapshots, including the data hashed for incremental reads.
type boardInfo struct {
	boardSummary
	Description string `json:"description"`
	ReviewRisk  string `json:"review_risk,omitempty"`
}
type boardContext struct {
	boardInfo
	Columns   []columnInfo `json:"columns"`
	Tags      []tagInfo    `json:"tags"`
	Engineers []memberInfo `json:"engineers"`
}
type columnInfo struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Instruction   string `json:"instruction"`
	WorkflowStage string `json:"workflow_stage,omitempty"`
	HumanGate     bool   `json:"human_gate,omitempty"`
	IsDone        bool   `json:"is_done"`
	NextColumnID  int64  `json:"next_column_id"`
}
type memberInfo struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	RoleID   int64  `json:"role_id,omitempty"`
	RoleName string `json:"role_name,omitempty"`
	Prompt   string `json:"prompt"`
}
type tagInfo struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
}

func infoOf(b *kanban.Board) boardInfo {
	return boardInfo{boardSummary{b.ID, b.Name, b.Slug, b.ProjectPath}, b.Description, b.ReviewRisk}
}
func columnOf(c *kanban.Column) columnInfo {
	return columnInfo{c.ID, c.Name, c.Instruction, c.WorkflowStage, c.HumanGate, c.IsDone, c.NextColumnID}
}
func columnsOf(cols []*kanban.Column) []columnInfo {
	out := make([]columnInfo, len(cols))
	for i, c := range cols {
		out[i] = columnOf(c)
	}
	return out
}
func contextOf(b *kanban.BoardDetail) boardContext {
	out := boardContext{boardInfo: infoOf(b.Board), Columns: columnsOf(b.Columns), Tags: make([]tagInfo, len(b.Tags)), Engineers: make([]memberInfo, len(b.Engineers))}
	for i, t := range b.Tags {
		out.Tags[i] = tagInfo{t.ID, t.Text}
	}
	for i, e := range b.Engineers {
		out.Engineers[i] = memberInfo{e.ID, e.Name, e.Kind, e.RoleID, e.RoleName, e.Prompt}
	}
	return out
}
