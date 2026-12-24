package kanban

import (
	"strings"
	"testing"
)

// TestTestRunInput 验证损坏的时间、状态、退出码和未脱敏命令不会被当作检查点。
func TestTestRunInput(t *testing.T) {
	line := "a " + strings.Repeat("a", 40) + " arm go-test unit 100 120 passed 0 normal evidence"
	for _, pair := range [][2]string{{"arm", "https://example.com"}, {"go-test", "go;ls"}, {"100", "121"}, {"120", "0"}, {"passed", "unknown"}, {"passed", "failed"}, {"evidence", strings.Repeat("x", 49)}, {"normal", "other"}} {
		if _, err := parseTestRun(strings.Replace(line, pair[0], pair[1], 1)); err == nil {
			t.Fatal(pair)
		}
	}
}

// TestTestRunOverlap 用三路并发、间隙和跨版本案例验证累计时长与跨度不是同一个值。
func TestTestRunOverlap(t *testing.T) {
	sha := strings.Repeat("a", 40)
	other := strings.Repeat("b", 40)
	runs := map[string]TestRun{}
	for _, line := range []string{
		"a " + sha + " arm go-test unit 100 120 passed 0 normal log1",
		"b " + sha + " arm go-test unit 105 115 interrupted - normal log2",
		"c " + sha + " arm go-test unit 106 110 failed 1 rerun log3",
		"d " + other + " arm go-test unit 130 140 passed 0 normal log4",
		"e " + other + " amd go-test unit 150 0 running - normal log5",
	} {
		r, err := parseTestRun(line)
		if err != nil {
			t.Fatal(err)
		}
		if err := mergeTestRun(runs, r); err != nil {
			t.Fatal(err)
		}
	}
	got := summarizeRuns(runs)
	if got.ByCommand["go-test"] != 44 || got.Overlap != 14 || got.Span != 40 || got.Duplicates != 1 || got.Reruns != 1 || got.DuplicateRate != 0.2 {
		t.Fatal(got)
	}
	r := runs["a"]
	r.State = "running"
	if err := mergeTestRun(runs, r); err == nil {
		t.Fatal("不能改写终态")
	}
}

func TestTestReceiptHistoryConflict(t *testing.T) {
	sha := strings.Repeat("a", 40)
	old := "BUILD " + sha + " arm go-test unit 100 120 passed 0 normal log1"
	comments := []*Comment{{AuthorKind: string(ActorAgent), Ext: `{"test_runs":["` + old + `"]}`}}
	fresh := "BUILD " + sha + " arm go-test unit 200 220 passed 0 normal log2"
	for _, tc := range []struct {
		name, summary string
		bad           bool
	}{
		{"historical collision", testPrefix + " " + fresh, true},
		{"same-run replay", testPrefix + " " + old, false},
		{"corrected label", testPrefix + " " + strings.Replace(fresh, "BUILD", "DEV-BUILD", 1), false},
		{"same submission collision", testPrefix + " " + strings.Replace(fresh, "BUILD", "NEW", 1) + "\n" + testPrefix + " " + strings.Replace(old, "BUILD", "NEW", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTestReceiptLines(tc.summary, comments...)
			if (err != nil) != tc.bad {
				t.Fatalf("bad=%t, error=%v", tc.bad, err)
			}
		})
	}
}
