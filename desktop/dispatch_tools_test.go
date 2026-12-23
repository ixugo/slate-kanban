package desktop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func dispatchToolForTest(url, name string, args any) error {
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	req, err := http.NewRequest("POST", url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var out struct {
		Result *struct {
			IsError bool
			Content any
		}
		Error any
	}
	if err = json.NewDecoder(res.Body).Decode(&out); err != nil {
		return fmt.Errorf("status %d: %w", res.StatusCode, err)
	}
	if out.Result == nil || out.Result.IsError {
		return fmt.Errorf("tool error %+v %+v", out.Result, out.Error)
	}
	return nil
}

func mustCard(t *testing.T, core kanban.Core, id int64) *kanban.CardDetail {
	t.Helper()
	card, err := core.GetCardDetail(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return card
}
