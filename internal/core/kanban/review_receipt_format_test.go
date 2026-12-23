package kanban

import "testing"

func TestFailedReviewReceiptLocalizedBlockerDelimiters(t *testing.T) {
	for _, line := range []string{
		"- [ ] R1-01 阻塞（评论 ID 42）：可执行的具体缺陷",
		"- [ ] R1-02 阻塞(comment ID 43): observed mismatch",
		"- [ ] R1-03 阻塞（合法描述）",
		"- [ ] R1-04 阻塞：缺少结果",
	} {
		if err := ValidateFailedReviewReceipt(line, false); err != nil {
			t.Errorf("valid blocker %q: %v", line, err)
		}
		parsed, err := parseReviewBlockers(line)
		if err != nil || len(parsed) != 1 {
			t.Fatalf("parsed=%v err=%v", parsed, err)
		}
	}
	for _, line := range []string{
		"- [ ] R1-01 阻塞（评论 ID 42）",
		"- [ ] R1-01 阻塞(comment ID 43):",
		"- [ ] R1-01 阻塞（）",
		"- [ ] R1-01 阻塞（未闭合",
		"- [ ] R1-01 阻塞具体描述",
		"- [ ] R1-01 阻塞：",
		"- [ ] R1-01 阻塞 具体缺陷\n- [ ] R1-01 阻塞 第二个缺陷",
	} {
		if err := ValidateFailedReviewReceipt(line, false); err == nil {
			t.Errorf("malformed blocker accepted: %q", line)
		}
	}
	if ValidateFailedReviewReceipt("no blockers", true) == nil {
		t.Fatal("correction accepted without independent blocker")
	}
}
