package desktop

import (
	"errors"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func TestStructuredDevelopmentReceiptValidation(t *testing.T) {
	comments := []*kanban.Comment{{AuthorKind: string(kanban.ActorAgent), Ext: `{"rework_state":"blocked","rework_items":{"R1-01":""}}`}}
	const typed = `{"outcome":"ready","summary":"Actual human summary","items":"- [x] Complete","replies":[{"id":"R1-01","text":"Boundary regression verified"}],"delivery_scope":{"kind":"full"}}`
	reply, err := parseDispatchReply([]byte(typed))
	if err != nil {
		t.Fatal(err)
	}
	if reply.DeliveryScope == nil || reply.DeliveryScope.Kind != "full" || len(reply.Replies) != 1 || checkHostScope(reply, true) != nil || validateDevelopmentReceipt(reply, comments) != nil {
		t.Fatalf("typed reply rejected: %+v", reply)
	}
	for _, tc := range []struct{ old, new, field string }{
		{`"replies":[{"id":"R1-01","text":"Boundary regression verified"}]`, `"replies":"R1-01"`, "replies"},
		{`"delivery_scope":{"kind":"full"}`, `"delivery_scope":"full"`, "delivery_scope"},
		{`"text":"Boundary regression verified"`, `"text":123`, "text"},
	} {
		_, err := parseDispatchReply([]byte(strings.Replace(typed, tc.old, tc.new, 1)))
		if err == nil || !errors.Is(err, errReceiptJSON) || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("field error not identified %s: %v", tc.field, err)
		}
	}
	reply, err = parseDispatchReply([]byte(strings.Replace(typed, `,"delivery_scope":{"kind":"full"}`, "", 1)))
	if err != nil || !errors.Is(checkHostScope(reply, true), errReceiptScope) {
		t.Fatalf("missing scope not rejected: %v", err)
	}
	reply, err = parseDispatchReply([]byte(strings.Replace(typed, `,"replies":[{"id":"R1-01","text":"Boundary regression verified"}]`, "", 1)))
	if err != nil || validateDevelopmentReceipt(reply, comments) == nil {
		t.Fatalf("missing replies not rejected: %v", err)
	}
	reply, err = parseDispatchReply([]byte(strings.Replace(typed, "Actual human summary", "- [x] R1-01 duplicate evidence", 1)))
	if err != nil || validateDevelopmentReceipt(reply, comments) == nil {
		t.Fatalf("dual replies not rejected: %v", err)
	}
	reply, err = parseDispatchReply([]byte(strings.Replace(typed, "Actual human summary", `Actual human summary\nSlate scope: {\"kind\":\"full\"}`, 1)))
	if err != nil || checkHostScope(reply, true) == nil {
		t.Fatalf("dual scope not rejected: %v", err)
	}
	legacy, err := parseDispatchReply([]byte(`{"outcome":"ready","summary":"- [x] R1-01 Legacy verified\nSlate scope: {\"kind\":\"full\"}","items":"- [x] Complete"}`))
	if err != nil || checkHostScope(legacy, true) != nil || validateDevelopmentReceipt(legacy, comments) != nil {
		t.Fatalf("legacy receipt broken: %v", err)
	}
}
