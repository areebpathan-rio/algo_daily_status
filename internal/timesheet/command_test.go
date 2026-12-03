package timesheet

import (
	"strings"
	"testing"
	"time"
)

func TestParseCommand(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Kolkata")
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, loc)
	cases := []struct {
		in        string
		action    Action
		month     string
		preview   bool
		overwrite string
		date      string
		acts      string
		note      string
		errSub    string
	}{
		{in: "fill timesheet for november", action: ActionFill, month: "2026-11"},
		{in: "Fill Timesheet for Nov 2026.", action: ActionFill, month: "2026-11"},
		{in: "fill timesheet 2026-11", action: ActionFill, month: "2026-11"},
		{in: "fill timesheet 11/2026", action: ActionFill, month: "2026-11"},
		{in: "fill timesheet", action: ActionFill, month: "2026-12"},
		{in: "fill my timesheet for last month", action: ActionFill, month: "2026-11"},
		{in: "fill timesheet for january", action: ActionFill, month: "2026-01"},
		{in: "fill timesheet for november preview", action: ActionFill, month: "2026-11", preview: true},
		{in: "preview fill timesheet for november", action: ActionFill, month: "2026-11", preview: true},
		{in: "fill timesheet preview for nov", action: ActionFill, month: "2026-11", preview: true},
		{in: "fill timesheet for november overwrite 07-Nov,12-Nov", action: ActionFill, month: "2026-11", overwrite: "2026-11-07,2026-11-12"},
		{in: "fill timesheet for november overwrite 7 nov and 12", action: ActionFill, month: "2026-11", overwrite: "2026-11-07,2026-11-12"},
		{in: "fill timesheet for november overwrite 07-Dec", errSub: "is not in November 2026"},
		{in: "fill timesheet for 2027-01", errSub: "in the future"},
		{in: "fill timesheet for blah", errSub: "couldn't read the month"},
		{in: "timesheet 10-Nov: Leave", action: ActionManual, month: "2026-11", date: "2026-11-10", note: "Leave"},
		{in: "timesheet 10 nov: Worked on X; Fixed Y", action: ActionManual, month: "2026-11", date: "2026-11-10", acts: "Worked on X|Fixed Y"},
		{in: "timesheet 2026-11-10: Fixed login", action: ActionManual, month: "2026-11", date: "2026-11-10", acts: "Fixed login"},
		{in: "timesheet 25-Dec-2026: Fixed login", errSub: "in the future"},
		{in: "timesheet 25-Dec: Fixed login", action: ActionManual, month: "2025-12", date: "2025-12-25", acts: "Fixed login"},
		{in: "timesheet status", action: ActionStatus},
		{in: "cancel timesheet", action: ActionCancel},
		{in: "Yes, fill", action: ActionConfirm},
		{in: "yes fill it", action: ActionConfirm},
		{in: "IP - fill the timesheet form for client", action: 0},
		{in: "Fixed timesheet bug", action: 0},
		{in: "yes", action: 0},
	}
	for _, c := range cases {
		cmd, ok, err := ParseCommand(c.in, now)
		if c.errSub != "" {
			if !ok || err == nil || !strings.Contains(err.Error(), c.errSub) {
				t.Errorf("%q: want error containing %q, got ok=%v err=%v", c.in, c.errSub, ok, err)
			}
			continue
		}
		if c.action == 0 {
			if ok {
				t.Errorf("%q: should not be a command, got %+v", c.in, cmd)
			}
			continue
		}
		if !ok || err != nil {
			t.Errorf("%q: ok=%v err=%v", c.in, ok, err)
			continue
		}
		if cmd.Action != c.action || cmd.Preview != c.preview || strings.Join(cmd.Overwrite, ",") != c.overwrite ||
			cmd.Date != c.date || strings.Join(cmd.Activities, "|") != c.acts || cmd.Note != c.note {
			t.Errorf("%q: got %+v", c.in, cmd)
		}
		if c.month != "" && cmd.Month.String() != c.month {
			t.Errorf("%q: month %s, want %s", c.in, cmd.Month, c.month)
		}
	}
}

func TestParseCommandYearBoundary(t *testing.T) {
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	cmd, ok, err := ParseCommand("fill timesheet for december", now)
	if !ok || err != nil || cmd.Month.String() != "2026-12" {
		t.Fatalf("got %+v ok=%v err=%v", cmd, ok, err)
	}
	cmd, ok, err = ParseCommand("timesheet 31-Dec: Fixed it", now)
	if !ok || err != nil || cmd.Date != "2026-12-31" {
		t.Fatalf("got %+v ok=%v err=%v", cmd, ok, err)
	}
}
