package timesheet

import (
	"strings"
	"testing"
	"time"

	"algo-daily-status/internal/status"
)

func TestSummarizeSkillExamples(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   "NW: Fix Glomore PO-to-SO Line Item Delivery Dates - Fixed live issue where PO-to-SO creation applied the same date to every line; verified on staging and deployed to production",
			want: "Fixed Glomore PO-to-SO Line Item Delivery Dates",
		},
		{
			in:   "Code Review & Improvements (Claude Review) - CMP - Completed testing of PR #84 (323f22b) security hardening and bug fixes",
			want: "Completed testing of PR #84 security hardening and bug fixes",
		},
		{
			in:   "=> While testing production order script some dialogue box issues came, so fixed those issues",
			want: "Tested production order script",
		},
	}
	for _, c := range cases {
		got := Summarize(nil, FreeTextItems(c.in))
		if len(got) != 1 || !strings.HasPrefix(got[0], c.want) {
			t.Errorf("Summarize(%q)\n got %q\nwant prefix %q", c.in, got, c.want)
		}
	}
}

func TestSummarizeRoundTripFromFormattedEOD(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Kolkata")
	day := time.Date(2026, 11, 17, 18, 30, 0, 0, loc)
	tasks := []status.Task{
		{ID: "T1", Description: "Fix PO-to-SO delivery dates", Status: status.StatusCMP, Priority: status.PriorityH},
		{ID: "T2", Description: "Implement issue goods screen", Status: status.StatusIP, Priority: status.PriorityM},
		{ID: "T3", Description: "Write UAT test cases", Status: status.StatusDEF, Priority: status.PriorityL},
		{ID: "T4", Description: "Production order dialog issues", ActualOutcome: "Fixed dialogue box issues in production order script", Status: status.StatusCMP, Priority: status.PriorityM, IsNewWork: true},
		{ID: "T5", Description: "Client sign-off", Status: status.StatusBLK, Priority: status.PriorityM},
	}
	eod, err := status.FormatEOD(day, tasks, "", "", "Continue issue goods")
	if err != nil {
		t.Fatal(err)
	}
	noon, err := status.FormatNOON(day, tasks[:3], "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var blocks []Block
	for _, txt := range []string{noon, eod} {
		b, ok := ParseStatusBlock(txt)
		if !ok {
			t.Fatalf("not parsed:\n%s", txt)
		}
		if b.Date != "2026-11-17" {
			t.Fatalf("date = %s", b.Date)
		}
		blocks = append(blocks, b)
	}
	got := Summarize(blocks, nil)
	want := []string{
		"Fixed PO-to-SO delivery dates",
		"Fixed dialogue box issues in production order script",
		"Worked on implementing issue goods screen",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestSummarizeBODOnlyAndStatusLog(t *testing.T) {
	rec := status.LogRecord{Date: "2026-11-18", Slot: status.SlotBOD, Tasks: []status.Task{
		{ID: "T1", Description: "Review PR #91", Status: status.StatusIP},
		{ID: "T2", Description: "Plan sprint", Status: status.StatusNS},
	}}
	got := Summarize([]Block{BlockFromLog(rec)}, nil)
	if len(got) != 1 || got[0] != "Worked on reviewing PR #91" {
		t.Fatalf("got %q", got)
	}
}

func TestSummarizeDropsPlansAndDedupes(t *testing.T) {
	free := FreeTextItems(`Status:
=> Tested receipt goods flow on UAT
=> tested receipt goods flow on UAT
- Will deploy to production tomorrow
- Need to follow up with client
BLK - waiting on client data
Had meeting with Roy for ITR changes
ok`)
	got := Summarize(nil, free)
	want := []string{"Tested receipt goods flow on UAT", "Had meeting with Roy for ITR changes"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestSummarizeCapsAtFiveLines(t *testing.T) {
	var lines []string
	for _, s := range []string{"Fixed bug A in billing", "Fixed bug B in invoices", "Tested flow C on UAT", "Deployed build D to staging", "Reviewed PR #12 for search", "Updated docs for module E", "Created report F for finance"} {
		lines = append(lines, "=> "+s)
	}
	got := Summarize(nil, FreeTextItems(strings.Join(lines, "\n")))
	if len(got) != MaxLinesPerDay {
		t.Fatalf("got %d lines: %q", len(got), got)
	}
	last := got[len(got)-1]
	if !strings.HasPrefix(last, "Also worked on reviewing PR #12 for search, updating docs") || !strings.Contains(last, " and creating report F for finance") {
		t.Fatalf("overflow line = %q", last)
	}
}

func TestVerbForms(t *testing.T) {
	cases := map[string]string{
		"Fix login bug":            "Fixed login bug",
		"Create invoice API":       "Created invoice API",
		"Debug sync job":           "Debugged sync job",
		"Write unit tests":         "Wrote unit tests",
		"Setup Jenkins":            "Set up Jenkins",
		"Set up CI for repo":       "Set up CI for repo",
		"Working on ITR changes":   "Worked on ITR changes",
		"Deployed hotfix to UAT":   "Deployed hotfix to UAT",
		"Fixing pagination":        "Fixed pagination",
		"Glomore delivery dates":   "Worked on Glomore delivery dates",
		"Meeting with client team": "Had meeting with client team",
		"Verify ledger totals":     "Verified ledger totals",
		"Plan release":             "Planned release",
	}
	for in, want := range cases {
		if got := toPast(in); got != want {
			t.Errorf("toPast(%q) = %q, want %q", in, got, want)
		}
	}
	if got := toProgress("Create invoice API"); got != "Worked on creating invoice API" {
		t.Errorf("toProgress = %q", got)
	}
}
