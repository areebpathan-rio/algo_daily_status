package timesheet

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"algo-daily-status/internal/chat"
	"algo-daily-status/internal/status"
)

type fakeChat struct{ msgs []chat.Message }

func (f fakeChat) ListMessagesRange(_ context.Context, _ string, from, to time.Time) ([]chat.Message, error) {
	var out []chat.Message
	for _, m := range f.msgs {
		if !m.CreateTime.Before(from) && m.CreateTime.Before(to) {
			out = append(out, m)
		}
	}
	return out, nil
}

type fakeFiller struct {
	got    []FillEntry
	opts   FillOptions
	report func(entries []FillEntry) FillReport
}

func (f *fakeFiller) Fill(_ context.Context, _ YearMonth, entries []FillEntry, _ []string, opts FillOptions, notify func(string)) (FillReport, error) {
	f.got = append(f.got, entries...)
	f.opts = opts
	notify("Timesheet | sign in please")
	return f.report(entries), nil
}

func writeHistory(t *testing.T, path string, loc *time.Location) {
	t.Helper()
	day := time.Date(2026, 11, 3, 18, 30, 0, 0, loc)
	eod, _ := status.FormatEOD(day, []status.Task{
		{ID: "T1", Description: "Fix ledger rounding", Status: status.StatusCMP, Priority: status.PriorityH},
		{ID: "T2", Description: "Review PR #55", Status: status.StatusIP, Priority: status.PriorityM},
	}, "", "", "")
	if err := status.AppendHistory(path, day, status.SlotEOD, eod); err != nil {
		t.Fatal(err)
	}
	// 04-Nov is also in the status log, which must win.
	day4 := time.Date(2026, 11, 4, 18, 30, 0, 0, loc)
	eod4, _ := status.FormatEOD(day4, []status.Task{{ID: "T1", Description: "From history", Status: status.StatusCMP}}, "", "", "")
	if err := status.AppendHistory(path, day4, status.SlotEOD, eod4); err != nil {
		t.Fatal(err)
	}
}

func newTestService(t *testing.T, filler Filler) (*Service, string, *time.Location) {
	t.Helper()
	loc, _ := time.LoadLocation("Asia/Kolkata")
	dir := t.TempDir()
	hist := filepath.Join(dir, "history.md")
	writeHistory(t, hist, loc)
	logDir := filepath.Join(dir, "status-log")
	if err := status.AppendStatusLog(logDir, time.Date(2026, 11, 4, 18, 30, 0, 0, loc), status.SlotEOD, []status.Task{
		{ID: "T1", Description: "Deploy invoice API to UAT", Status: status.StatusCMP},
	}); err != nil {
		t.Fatal(err)
	}
	msgs := []chat.Message{
		// 05-Nov: free text from the user.
		{Name: "m1", Text: "=> Tested receipt goods flow on UAT\n=> will deploy tomorrow", CreateTime: time.Date(2026, 11, 5, 18, 0, 0, 0, loc), SenderName: "users/me", SenderType: "HUMAN"},
		// Someone else in the Space: ignored.
		{Name: "m2", Text: "=> Fixed something else", CreateTime: time.Date(2026, 11, 5, 18, 5, 0, 0, loc), SenderName: "users/other", SenderType: "HUMAN"},
		// The agent's own reminder: ignored.
		{Name: "m3", Text: "BOD Status Reminder (10:00 AM | 06-Nov-2026): Please share", CreateTime: time.Date(2026, 11, 6, 10, 0, 0, 0, loc), SenderName: "users/me", SenderType: "HUMAN"},
		// A command: ignored.
		{Name: "m4", Text: "fill timesheet for november", CreateTime: time.Date(2026, 11, 6, 11, 0, 0, 0, loc), SenderName: "users/me", SenderType: "HUMAN"},
		// 03-Nov free text: the history already covers that day, so this is not used.
		{Name: "m5", Text: "=> Something only in chat", CreateTime: time.Date(2026, 11, 3, 12, 0, 0, 0, loc), SenderName: "users/me", SenderType: "HUMAN"},
	}
	svc := &Service{
		Collector: &Collector{StatusLogDir: logDir, HistoryFile: hist, Chat: fakeChat{msgs}, SpaceID: "spaces/X", Loc: loc,
			IsAgentText: func(s string) bool { return strings.HasPrefix(s, "BOD Status Reminder") }},
		Store:  Store{Dir: filepath.Join(dir, "timesheets")},
		Filler: filler,
		Loc:    loc,
		Now:    func() time.Time { return time.Date(2026, 12, 2, 11, 0, 0, 0, loc) },
	}
	return svc, dir, loc
}

func TestServicePreviewThenConfirmedFill(t *testing.T) {
	filler := &fakeFiller{report: func(entries []FillEntry) FillReport {
		var r FillReport
		for _, e := range entries {
			st := StatusFilled
			if e.Date == "2026-11-05" {
				st = StatusHasOtherText
			}
			r.Results = append(r.Results, DayResult{Date: e.Date, Status: st, Existing: "typed by hand"})
		}
		r.EmptyRows = []string{"2026-11-10", "2026-11-11"}
		return r
	}}
	svc, _, _ := newTestService(t, filler)
	ym := YearMonth{Year: 2026, Month: time.November}

	out := svc.Run(context.Background(), Request{Month: ym, Preview: true, SenderID: "users/me"}, nil)
	if !out.AwaitingConfirm || len(filler.got) != 0 {
		t.Fatalf("preview must not fill: %+v", out)
	}
	all := strings.Join(out.Messages, "\n")
	for _, want := range []string{
		"03-Nov (Tue): Fixed ledger rounding; Worked on reviewing PR #55",
		"04-Nov (Wed): Deployed invoice API to UAT",
		"05-Nov (Thu): Tested receipt goods flow on UAT",
		"Reply Yes to fill HRMS",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("preview missing %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "Something only in chat") || strings.Contains(all, "something else") || strings.Contains(all, "From history") {
		t.Errorf("preview used a lower-priority or foreign source:\n%s", all)
	}

	var progress []string
	out = svc.Run(context.Background(), Request{Month: ym, Confirmed: true}, func(s string) { progress = append(progress, s) })
	if len(filler.got) != 3 || filler.got[0].Text != "Fixed ledger rounding\nWorked on reviewing PR #55" {
		t.Fatalf("filled %+v", filler.got)
	}
	res := strings.Join(out.Messages, "\n")
	for _, want := range []string{"Filled 2 ·", "Kept existing text 1", "05-Nov: typed by hand", "fill timesheet for november overwrite 05-Nov",
		"Days in HRMS with no status: 10-Nov, 11-Nov", "left to you"} {
		if !strings.Contains(res, want) {
			t.Errorf("result missing %q:\n%s", want, res)
		}
	}
	if len(progress) < 2 {
		t.Errorf("progress = %q", progress)
	}

	mf, _ := svc.Store.Load(ym)
	if mf.Days["2026-11-03"].FilledAt == "" || mf.Days["2026-11-05"].FilledAt != "" || len(mf.Gaps) != 2 {
		t.Fatalf("month file after fill: %+v gaps=%+v", mf.Days, mf.Gaps)
	}

	// A second fill only retries what is not filled yet.
	filler.got = nil
	svc.Run(context.Background(), Request{Month: ym}, nil)
	if len(filler.got) != 1 || filler.got[0].Date != "2026-11-05" {
		t.Fatalf("second fill entries = %+v", filler.got)
	}

	// Leave for a gap day removes it from the gaps; manual text survives regeneration.
	if _, err := svc.SetManual("2026-11-10", nil, "Leave"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetManual("2026-11-04", []string{"My own words"}, ""); err != nil {
		t.Fatal(err)
	}
	svc.Run(context.Background(), Request{Month: ym, Preview: true}, nil)
	mf, _ = svc.Store.Load(ym)
	if mf.Days["2026-11-04"].Activities[0] != "My own words" || mf.Days["2026-11-04"].Source != SourceManual {
		t.Fatalf("manual day replaced: %+v", mf.Days["2026-11-04"])
	}
	for _, g := range mf.Gaps {
		if g.Date == "2026-11-10" {
			t.Fatal("leave day still listed as a gap")
		}
	}

	// The file stays readable by timesheet-sync's hrms.mjs (same keys).
	raw, _ := os.ReadFile(svc.Store.FilePath(ym))
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"month", "updatedAt", "days", "gaps"} {
		if _, ok := generic[k]; !ok {
			t.Errorf("activities.json missing %q", k)
		}
	}
	md, err := os.ReadFile(filepath.Join(svc.Store.MonthDir(ym), "activities.md"))
	if err != nil || !strings.Contains(string(md), "| 03/11/2026 | Tue | Fixed ledger rounding<br>Worked on reviewing PR #55 |") {
		t.Fatalf("activities.md:\n%s", md)
	}
}

func TestServiceNoStatuses(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Kolkata")
	svc := &Service{Collector: &Collector{Loc: loc}, Store: Store{Dir: t.TempDir()}, Loc: loc}
	out := svc.Run(context.Background(), Request{Month: YearMonth{Year: 2026, Month: time.October}}, nil)
	if len(out.Messages) != 1 || !strings.Contains(out.Messages[0], "found no statuses for October 2026") {
		t.Fatalf("%+v", out)
	}
}

func TestMergeRules(t *testing.T) {
	mf := &MonthFile{Days: map[string]*Day{
		"2026-11-02": {Activities: []string{"old"}, FilledAt: "2026-11-30T00:00:00Z"},
		"2026-11-03": {Activities: []string{"old"}},
		"2026-11-04": {Activities: []string{"mine"}, Source: SourceManual},
		"2026-11-05": {Activities: []string{"old"}, FilledAt: "2026-11-30T00:00:00Z"},
	}, Gaps: []Gap{{Date: "2026-11-06"}}}
	gen := map[string]Generated{
		"2026-11-02": {Activities: []string{"new"}}, "2026-11-03": {Activities: []string{"new"}},
		"2026-11-04": {Activities: []string{"new"}}, "2026-11-05": {Activities: []string{"new"}},
		"2026-11-06": {Activities: []string{"new"}},
	}
	mf.Merge(gen, map[string]bool{"2026-11-05": true})
	check := func(d, want string, filled bool) {
		t.Helper()
		if got := mf.Days[d].Activities[0]; got != want || (mf.Days[d].FilledAt != "") != filled {
			t.Errorf("%s: %q filled=%v", d, got, mf.Days[d].FilledAt != "")
		}
	}
	check("2026-11-02", "old", true)  // filled: kept
	check("2026-11-03", "new", false) // not filled: replaced
	check("2026-11-04", "mine", false)
	check("2026-11-05", "new", false) // overwrite: regenerated, filled again later
	check("2026-11-06", "new", false)
	if len(mf.Gaps) != 0 {
		t.Errorf("gap not removed: %+v", mf.Gaps)
	}
}

func TestSplitMessage(t *testing.T) {
	var lines []string
	for i := 0; i < 200; i++ {
		lines = append(lines, strings.Repeat("x", 40))
	}
	parts := splitMessage("Header\n"+strings.Join(lines, "\n"), "Header (continued)")
	if len(parts) < 2 {
		t.Fatalf("parts = %d", len(parts))
	}
	for _, p := range parts {
		if len(p) > maxMessageChars {
			t.Fatalf("part too long: %d", len(p))
		}
	}
	if !strings.HasPrefix(parts[1], "Header (continued)") {
		t.Fatalf("continuation header missing: %q", parts[1][:30])
	}
}
