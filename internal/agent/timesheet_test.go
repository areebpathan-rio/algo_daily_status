package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"algo-daily-status/internal/status"
	"algo-daily-status/internal/timesheet"
)

type fakeRunner struct {
	mu      sync.Mutex
	reqs    []timesheet.Request
	outcome func(req timesheet.Request) timesheet.Outcome
	manual  []string
}

func (f *fakeRunner) Run(_ context.Context, req timesheet.Request, notify func(string)) timesheet.Outcome {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	notify("Timesheet | progress")
	if f.outcome != nil {
		return f.outcome(req)
	}
	return timesheet.Outcome{Messages: []string{"Timesheet | done " + req.Month.String()}, Summary: "done"}
}

func (f *fakeRunner) SetManual(date string, acts []string, note string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.manual = append(f.manual, date+"="+strings.Join(acts, ";")+note)
	return "Timesheet | Saved " + date, nil
}

func (f *fakeRunner) requests() []timesheet.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]timesheet.Request(nil), f.reqs...)
}

// waitJob waits until the job goroutine has posted its final event.
func waitJob(t *testing.T, s *Scheduler) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(s.events) >= 2 { // progress + done
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timesheet job did not finish")
}

func sentContaining(sent []string, sub string) int {
	n := 0
	for _, s := range sent {
		if strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

func TestTimesheetCommandBeforeBODIsNotABODTask(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	runner := &fakeRunner{}
	sched.SetTimesheet(runner)
	ctx := context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 2, h, m, 0, 0, loc) }

	if err := sched.Tick(ctx, at(9, 0)); err != nil {
		t.Fatal(err)
	}
	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(9, 5), "fill timesheet for november")
	fc.messages[len(fc.messages)-1].SenderName = "users/42"
	if err := sched.Tick(ctx, at(9, 5)); err != nil {
		t.Fatal(err)
	}
	if sched.state.BODFinalized {
		t.Fatal("the command was treated as BOD task pointers")
	}
	waitJob(t, sched)
	if err := sched.Tick(ctx, at(9, 6)); err != nil {
		t.Fatal(err)
	}
	reqs := runner.requests()
	if len(reqs) != 1 || reqs[0].Month.String() != "2026-11" || reqs[0].Preview || reqs[0].SenderID != "users/42" {
		t.Fatalf("requests = %+v", reqs)
	}
	if sentContaining(fc.sent, "Timesheet | Working on November 2026") != 1 ||
		sentContaining(fc.sent, "Timesheet | progress") != 1 ||
		sentContaining(fc.sent, "Timesheet | done 2026-11") != 1 {
		t.Fatalf("sent = %q", fc.sent)
	}
	if sched.state.TimesheetJob != "" || sched.jobRunning || sched.state.TimesheetLast != "done" {
		t.Fatalf("job state not cleared: %+v running=%v", sched.state.TimesheetJob, sched.jobRunning)
	}
}

func TestTimesheetPreviewThenYesFills(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	runner := &fakeRunner{outcome: func(req timesheet.Request) timesheet.Outcome {
		if req.Preview {
			return timesheet.Outcome{Messages: []string{"Timesheet | preview lines\nReply Yes to fill"}, AwaitingConfirm: true}
		}
		return timesheet.Outcome{Messages: []string{"Timesheet | filled"}}
	}}
	sched.SetTimesheet(runner)
	ctx := context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 2, h, m, 0, 0, loc) }
	_ = sched.Tick(ctx, at(11, 0))

	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 1), "fill timesheet for nov preview overwrite 07-Nov")
	_ = sched.Tick(ctx, at(11, 1))
	waitJob(t, sched)
	_ = sched.Tick(ctx, at(11, 2))
	if sched.state.TimesheetPending == nil || sched.state.TimesheetPending.Month != "2026-11" {
		t.Fatalf("pending = %+v", sched.state.TimesheetPending)
	}

	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 3), "Yes")
	_ = sched.Tick(ctx, at(11, 3))
	waitJob(t, sched)
	_ = sched.Tick(ctx, at(11, 4))

	reqs := runner.requests()
	if len(reqs) != 2 || !reqs[0].Preview || !reqs[1].Confirmed || reqs[1].Overwrite[0] != "2026-11-07" {
		t.Fatalf("requests = %+v", reqs)
	}
	if sched.state.TimesheetPending != nil || sentContaining(fc.sent, "Timesheet | filled") != 1 {
		t.Fatalf("pending=%+v sent=%q", sched.state.TimesheetPending, fc.sent)
	}
}

func TestTimesheetPlainYesGoesToTheLatestQuestion(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	runner := &fakeRunner{outcome: func(req timesheet.Request) timesheet.Outcome {
		return timesheet.Outcome{Messages: []string{"Timesheet | preview"}, AwaitingConfirm: req.Preview}
	}}
	sched.SetTimesheet(runner)
	ctx := context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 2, h, m, 0, 0, loc) }
	_ = sched.Tick(ctx, at(11, 0))

	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 1), "preview fill timesheet for november")
	_ = sched.Tick(ctx, at(11, 1))
	waitJob(t, sched)
	_ = sched.Tick(ctx, at(11, 2))

	// A newer working-day question is now open.
	sched.state.WorkingDayPromptSent = true
	sched.state.WorkingDayPromptAt = at(11, 5)
	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 6), "Yes")
	_ = sched.Tick(ctx, at(11, 6))
	if !sched.state.WorkingDayConfirmed || sched.state.TimesheetPending == nil {
		t.Fatalf("plain Yes should answer the newer working-day question; confirmed=%v pending=%v", sched.state.WorkingDayConfirmed, sched.state.TimesheetPending)
	}

	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 7), "yes fill")
	_ = sched.Tick(ctx, at(11, 7))
	waitJob(t, sched)
	_ = sched.Tick(ctx, at(11, 8))
	if reqs := runner.requests(); len(reqs) != 2 || !reqs[1].Confirmed {
		t.Fatalf("\"yes fill\" should confirm the preview; requests = %+v", reqs)
	}
}

func TestTimesheetPreviewExpiresAndNoCancels(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	runner := &fakeRunner{outcome: func(req timesheet.Request) timesheet.Outcome {
		return timesheet.Outcome{Messages: []string{"Timesheet | preview"}, AwaitingConfirm: true}
	}}
	sched.SetTimesheet(runner)
	ctx := context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 2, h, m, 0, 0, loc) }
	_ = sched.Tick(ctx, at(11, 0))

	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 1), "fill timesheet preview")
	_ = sched.Tick(ctx, at(11, 1))
	waitJob(t, sched)
	_ = sched.Tick(ctx, at(11, 2))
	if sched.state.TimesheetPending == nil {
		t.Fatal("expected a pending preview")
	}
	_ = sched.Tick(ctx, at(12, 5))
	if sched.state.TimesheetPending != nil || sentContaining(fc.sent, "preview expired") != 1 {
		t.Fatalf("preview should have expired; sent=%q", fc.sent)
	}

	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(12, 10), "fill timesheet preview")
	_ = sched.Tick(ctx, at(12, 10))
	waitJob(t, sched)
	_ = sched.Tick(ctx, at(12, 11))
	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(12, 12), "No")
	_ = sched.Tick(ctx, at(12, 12))
	if sched.state.TimesheetPending != nil || sentContaining(fc.sent, "Cancelled. Nothing was typed") != 1 {
		t.Fatalf("No should cancel; sent=%q", fc.sent)
	}
	if len(runner.requests()) != 2 {
		t.Fatalf("No must not start a fill: %+v", runner.requests())
	}
}

func TestTimesheetErrorsAndManualAndInterrupted(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	runner := &fakeRunner{}
	sched.SetTimesheet(runner)
	ctx := context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 2, h, m, 0, 0, loc) }
	_ = sched.Tick(ctx, at(11, 0))

	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 1), "fill timesheet for 2027-03")
	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 2), "timesheet 10-Nov: Leave")
	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(11, 3), "timesheet status")
	_ = sched.Tick(ctx, at(11, 3))
	if sentContaining(fc.sent, "March 2027 is in the future") != 1 {
		t.Fatalf("expected a future-month error; sent=%q", fc.sent)
	}
	if len(runner.manual) != 1 || runner.manual[0] != "2026-11-10=Leave" {
		t.Fatalf("manual = %q", runner.manual)
	}
	if sentContaining(fc.sent, "No timesheet run yet") != 1 {
		t.Fatalf("status reply missing; sent=%q", fc.sent)
	}
	if len(runner.requests()) != 0 {
		t.Fatal("no job should have started")
	}

	// A job recorded in state.json but not running here means the agent restarted mid-run.
	sched.state.TimesheetJob = "November 2026"
	_ = sched.Tick(ctx, at(11, 10))
	if sched.state.TimesheetJob != "" || sentContaining(fc.sent, "was interrupted") != 1 {
		t.Fatalf("interrupted job not reported; sent=%q", fc.sent)
	}
}

func TestFinalizedStatusesAreWrittenToStatusLog(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	logDir := t.TempDir()
	sched.SetStatusLogDir(logDir)
	ctx := context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 11, 25, h, m, 0, 0, loc) }
	_ = sched.Tick(ctx, at(10, 0))
	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(10, 2), "IP - Fix ledger rounding\nReview PR #55")
	if err := sched.Tick(ctx, at(10, 2)); err != nil {
		t.Fatal(err)
	}
	recs, err := status.ReadStatusLog(logDir, 2026, time.November)
	if err != nil || len(recs) != 1 || recs[0].Slot != status.SlotBOD || recs[0].Date != "2026-11-25" || len(recs[0].Tasks) != 2 {
		t.Fatalf("status log = %+v err=%v", recs, err)
	}
}

func TestTimesheetCommandWhenDisabledIsNotABODTask(t *testing.T) {
	sched, fc, loc := newTestScheduler(t) // no SetTimesheet: feature off
	ctx := context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 2, h, m, 0, 0, loc) }
	_ = sched.Tick(ctx, at(10, 0))
	fc.pushUserMessage("spaces/AAQANHyHZ4w", at(10, 1), "fill timesheet for november")
	_ = sched.Tick(ctx, at(10, 1))
	if sched.state.BODFinalized || sentContaining(fc.sent, "turned off") != 1 {
		t.Fatalf("bod=%v sent=%q", sched.state.BODFinalized, fc.sent)
	}
}
