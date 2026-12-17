package kanbanapi_test

import (
	"net/http"
	"testing"
)

// engineerView 是接口返回里测试关心的工程师字段。
type engineerView struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Prompt  string `json:"prompt"`
	Avatar  string `json:"avatar"`
	Shelved bool   `json:"shelved"`
}

// TestEngineerTeamAPI 走一遍培养、修改、雪藏、招募、解绑，并确认没有删除接口、
// 看板详情里的 engineers 仍是团队成员。
func TestEngineerTeamAPI(t *testing.T) {
	s := newStack(t)
	b := s.newBoard(t, "ENG")

	made := decode[engineerView](t, s.human(t, http.MethodPost, "/engineers", map[string]any{
		"name": "培养一号", "kind": "backend", "prompt": "做后端",
	}))
	if made.ID == 0 || made.Name != "培养一号" || made.Avatar == "" || made.Shelved {
		t.Fatalf("培养结果不对: %+v", made)
	}
	wantFail(t, "名称为空", s.human(t, http.MethodPost, "/engineers", map[string]any{"name": "", "kind": "dev", "prompt": "x"}),
		http.StatusBadRequest, "ErrInvalidInput")

	shelved := decode[engineerView](t, s.human(t, http.MethodPatch, "/engineers/"+id(made.ID), map[string]any{"shelved": true}))
	if !shelved.Shelved || shelved.Name != "培养一号" {
		t.Fatalf("雪藏结果不对: %+v", shelved)
	}
	wantFail(t, "不存在", s.human(t, http.MethodPatch, "/engineers/9999", map[string]any{"name": "x"}), http.StatusNotFound, "ErrEngineerNotFound")
	list := decode[[]engineerView](t, s.human(t, http.MethodGet, "/engineers", nil))
	if len(list) == 0 || list[len(list)-1].ID != made.ID {
		t.Fatalf("雪藏的应排在列表最后: %+v", list)
	}

	wantFail(t, "花名必填", s.human(t, http.MethodPost, "/boards/"+id(b.ID)+"/team", map[string]any{"engineer_id": made.ID}), 400, "ErrInvalidInput")
	team := decode[[]engineerView](t, s.human(t, http.MethodPost, "/boards/"+id(b.ID)+"/team", map[string]any{"engineer_id": made.ID, "nickname": "Milo"}))
	if len(team) == 0 || team[len(team)-1].Name != "Milo" {
		t.Fatalf("招募后团队里应该有他: %+v", team)
	}
	wantFail(t, "招募不存在的人", s.human(t, http.MethodPost, "/boards/"+id(b.ID)+"/team", map[string]any{"engineer_id": 9999}),
		http.StatusNotFound, "ErrEngineerNotFound")
	detail := decode[struct {
		Engineers []engineerView `json:"engineers"`
	}](t, s.human(t, http.MethodGet, "/boards/"+id(b.ID), nil))
	if len(detail.Engineers) != len(team) {
		t.Fatalf("看板详情里的 engineers 应该是团队: %+v", detail.Engineers)
	}

	left := decode[[]engineerView](t, s.human(t, http.MethodDelete, "/boards/"+id(b.ID)+"/team/"+id(team[len(team)-1].ID), nil))
	if len(left) != len(team)-1 {
		t.Fatalf("解绑后团队应少一人: %+v", left)
	}
	if again := s.human(t, http.MethodDelete, "/boards/"+id(b.ID)+"/team/"+id(team[len(team)-1].ID), nil); again.Code != http.StatusOK {
		t.Fatalf("重复解绑应该成功: %d", again.Code)
	}
	if del := s.human(t, http.MethodDelete, "/engineers/"+id(made.ID), nil); del.Code != http.StatusNotFound {
		t.Fatalf("不应该有删除工程师的接口: %d", del.Code)
	}
}
