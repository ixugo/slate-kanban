package kanban_test

import (
	"errors"
	"sync"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// TestFreshClaimRace 同名并发新派发只能一个成功，防止两个会话重复操作同一工作树。
func TestFreshClaimRace(t *testing.T) {
	e := newClaimEnv(t)
	c := e.card(t, colDoing, "新派发")
	var wg sync.WaitGroup
	var results [8]error
	for i := range results {
		// 模拟八个使用相同账号的独立会话同时领卡。
		wg.Go(func() {
			_, results[i] = e.core.ClaimCard(t.Context(), testAgent, c.ID, kanban.ClaimCardInput{FreshOnly: true})
		})
	}
	wg.Wait()
	winners := 0
	for _, err := range results {
		if err == nil {
			winners++
		} else if !errors.Is(err, kanban.ErrCardClaimed) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("成功领取 %d 次", winners)
	}
}
