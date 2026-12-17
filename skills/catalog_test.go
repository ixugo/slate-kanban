package skills

import (
	"strings"
	"testing"
)

func TestDeliverySolutionInSkills(t *testing.T) {
	for _, name := range []string{DevelopmentName, WritingName, ReviewName} {
		doc, ok := Builtin(name)
		if !ok || strings.Count(doc.Body, "<!-- slate-delivery:solution -->") != 1 || !strings.Contains(doc.Body, "编程专业术语") {
			t.Errorf("%s missing technical solution instructions", name)
		}
	}
}

func TestRegressionGuidanceOnlyInReview(t *testing.T) {
	for _, name := range []string{DevelopmentName, ReviewName, WritingName} {
		doc, ok := Builtin(name)
		if !ok || strings.Contains(doc.Body, "关联回归") != (name == ReviewName) {
			t.Errorf("unexpected regression guidance for %s", name)
		}
	}
}
