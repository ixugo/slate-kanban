package kanban

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type scheduleFixtureTransport func(*http.Request) (*http.Response, error)

func (f scheduleFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestScheduleHTTPSReportBusinessContract(t *testing.T) {
	recipe := ScheduleRecipe{ScheduleRecipeInput: ScheduleRecipeInput{Kind: ScheduleModeFunction, Function: "https_json", Source: "https://example.com/report", TimeoutSeconds: 10, Contract: ScheduleContract{TrueField: "ready", RequiredFields: []string{"summary"}, ReportField: "summary"}}}
	cases := []struct {
		name, body    string
		code          int
		passed, retry bool
	}{
		{"valid", `{"ready":true,"summary":"Daily report"}`, 200, true, false},
		{"business false", `{"ready":false,"summary":"Daily report"}`, 200, false, false},
		{"missing", `{"ready":true}`, 200, false, false},
		{"string not boolean", `{"ready":"true","summary":"Daily report"}`, 200, false, false},
		{"network temporary", `{}`, 503, false, true},
		{"forbidden", `{}`, 403, false, false},
		{"malformed", `not JSON`, 200, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: scheduleFixtureTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != recipe.Source || req.Method != http.MethodGet {
					t.Fatal("unexpected request")
				}
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			})}
			got := executeRecipe(context.Background(), recipe, client)
			if (got.problem == "") != tc.passed || got.transient != tc.retry || calls != 1 {
				t.Fatalf("%+v calls=%d", got, calls)
			}
			if tc.passed && (got.validation != "passed" || got.delivery != "stored" || got.report != "Daily report") {
				t.Fatalf("%+v", got)
			}
		})
	}
}
func TestScheduleApprovedSourceValidation(t *testing.T) {
	for _, raw := range []string{"http://example.com/report", "https://user:pass@example.com", "https://127.0.0.1", "https://[::1]", "https://example.com:444", "https://192.168.0.1"} {
		if _, err := validateReportURL(raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, raw := range []string{"169.254.169.254", "100.64.1.2", "10.0.0.1", "::ffff:127.0.0.1", "192.0.2.4", "64:ff9b::7f00:1"} {
		if publicReportIP(netip.MustParseAddr(raw)) {
			t.Fatalf("accepted non-public address %s", raw)
		}
	}
	if _, err := validateReportURL("https://example.com/report"); err != nil {
		t.Fatal(err)
	}
}
func TestScheduleFreshnessAndCount(t *testing.T) {
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	r := ScheduleRecipe{ScheduleRecipeInput: ScheduleRecipeInput{Contract: ScheduleContract{ItemsField: "items", MinItems: 1, FreshnessField: "updated", MaxAgeSeconds: 60}}}
	truth := true
	x := scheduleExecution{Data: map[string]any{"items": []any{"record"}, "updated": now.Format(time.RFC3339)}, Report: "report", SelfSuccess: &truth}
	if out := verifyExecution(r, x, now); out.problem != "" {
		t.Fatal(out.problem)
	}
	x.Data["updated"] = now.Add(-time.Hour).Format(time.RFC3339)
	if out := verifyExecution(r, x, now); out.problem == "" {
		t.Fatal("outdated data accepted")
	}
	x.Data["updated"] = now.Format(time.RFC3339)
	x.Data["items"] = []any{}
	if out := verifyExecution(r, x, now); out.problem == "" {
		t.Fatal("empty output accepted")
	}
	x.Data["items"] = []any{"record"}
	x.SelfSuccess = nil
	if out := verifyExecution(r, x, now); out.problem == "" {
		t.Fatal("missing boolean accepted")
	}
}
