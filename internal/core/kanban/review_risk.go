package kanban

// ReviewRisk 是本机快照的试合并提示，不是正式审批凭证。
type ReviewRisk struct {
	Target    string   `json:"target"`
	Head      string   `json:"head"`
	State     string   `json:"state"`
	Shared    []string `json:"shared_paths"`
	Truncated bool     `json:"truncated"`
}
