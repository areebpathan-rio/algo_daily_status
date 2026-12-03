package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"algo-daily-status/internal/chat"
	"algo-daily-status/internal/status"
	"algo-daily-status/internal/timesheet"
)

// PreviewExpiry is how long a timesheet preview waits for a Yes (TS-14).
const PreviewExpiry = 60 * time.Minute

// TimesheetRunner runs timesheet jobs. *timesheet.Service implements it.
type TimesheetRunner interface {
	Run(ctx context.Context, req timesheet.Request, notify func(string)) timesheet.Outcome
	SetManual(date string, activities []string, note string) (string, error)
}

// TimesheetPending is a preview waiting for the user's Yes or No.
type TimesheetPending struct {
	Month     string    `json:"month"`
	Overwrite []string  `json:"overwrite,omitempty"`
	SenderID  string    `json:"sender_id,omitempty"`
	AskedAt   time.Time `json:"asked_at"`
}

// tsEvent carries progress and results from the job goroutine to the Tick goroutine,
// which is the only one that changes Scheduler state (no locks needed).
type tsEvent struct {
	text    string
	done    bool
	outcome timesheet.Outcome
	req     timesheet.Request
}

type timesheetState struct {
	ts         TimesheetRunner
	jobParent  context.Context
	jobRunning bool
	jobCancel  context.CancelFunc
	events     chan tsEvent
	outbox     []string
}

func newTimesheetState() timesheetState {
	return timesheetState{events: make(chan tsEvent, 256)}
}

// SetTimesheet enables the timesheet commands.
func (s *Scheduler) SetTimesheet(runner TimesheetRunner) { s.ts = runner }

// SetJobParent bounds every timesheet job: cancelling parent (agent shutdown) stops a
// running fill.
func (s *Scheduler) SetJobParent(parent context.Context) { s.jobParent = parent }

// SetStatusLogDir sets the folder for the structured status log used by the timesheet.
func (s *Scheduler) SetStatusLogDir(dir string) { s.statusLogDir = dir }

// IsAgentText reports whether text is a message the agent itself writes.
func IsAgentText(text string) bool { return isAgentText(text) }

// recordStatus appends a finalized status to the Markdown history and the status log.
func (s *Scheduler) recordStatus(localNow time.Time, slot status.Slot, formatted string, tasks []status.Task) error {
	if err := status.AppendHistory(s.historyFile, localNow, slot, formatted); err != nil {
		return err
	}
	if err := status.AppendStatusLog(s.statusLogDir, localNow, slot, tasks); err != nil {
		s.logger.Warn("could not write status log", "err", err)
	}
	return nil
}

// handleTimesheet handles timesheet commands and the Yes/No answer to a preview.
func (s *Scheduler) handleTimesheet(ctx context.Context, localNow time.Time, m chat.Message, text string) (bool, error) {
	cmd, recognized, perr := timesheet.ParseCommand(text, localNow)
	if s.ts == nil {
		if recognized { // never let a command fall through to BOD/NOON/EOD parsing
			return true, s.sendAndTrack(ctx, timesheet.MessagePrefix+" Timesheet commands are turned off in the agent settings (HRMS Timesheet section).")
		}
		return false, nil
	}
	if recognized {
		if perr != nil {
			return true, s.sendAndTrack(ctx, timesheet.MessagePrefix+" "+capitalize(perr.Error())+".")
		}
		return true, s.runTimesheetCommand(ctx, localNow, m, cmd)
	}

	if p := s.state.TimesheetPending; p != nil && s.timesheetPromptIsLatest() {
		if yes, ok := parseYesNo(text); ok {
			if yes {
				return true, s.confirmPreview(ctx, m)
			}
			s.state.TimesheetPending = nil
			return true, s.sendAndTrack(ctx, fmt.Sprintf("%s Cancelled. Nothing was typed in HRMS. The previewed lines stay saved, so a later \"fill timesheet\" reuses them.", timesheet.MessagePrefix))
		}
	}
	return false, nil
}

func (s *Scheduler) runTimesheetCommand(ctx context.Context, localNow time.Time, m chat.Message, cmd timesheet.Command) error {
	p := timesheet.MessagePrefix
	switch cmd.Action {
	case timesheet.ActionFill:
		if s.jobRunning {
			return s.sendAndTrack(ctx, fmt.Sprintf("%s Already working on %s. I'll post the result here when it's done.", p, s.state.TimesheetJob))
		}
		s.state.TimesheetPending = nil
		req := timesheet.Request{Month: cmd.Month, Preview: cmd.Preview, Overwrite: cmd.Overwrite, SenderID: m.SenderName}
		ack := fmt.Sprintf("%s Working on %s: reading your statuses and writing the activities…", p, cmd.Month.Label())
		if cmd.Preview {
			ack = fmt.Sprintf("%s Preparing a preview for %s. Nothing will be typed in HRMS until you reply Yes.", p, cmd.Month.Label())
		}
		if err := s.sendAndTrack(ctx, ack); err != nil {
			return err
		}
		s.startTimesheetJob(req)
		return nil

	case timesheet.ActionConfirm:
		if s.state.TimesheetPending == nil {
			return s.sendAndTrack(ctx, fmt.Sprintf("%s There is no preview waiting. Send \"fill timesheet for <month>\" (add \"preview\" to check the lines first).", p))
		}
		return s.confirmPreview(ctx, m)

	case timesheet.ActionCancel:
		switch {
		case s.state.TimesheetPending != nil:
			month := s.state.TimesheetPending.Month
			s.state.TimesheetPending = nil
			return s.sendAndTrack(ctx, fmt.Sprintf("%s Cancelled the %s fill. Nothing was typed in HRMS.", p, monthLabel(month)))
		case s.jobRunning && s.jobCancel != nil:
			s.jobCancel()
			return s.sendAndTrack(ctx, fmt.Sprintf("%s Stopping the running fill for %s…", p, s.state.TimesheetJob))
		}
		return s.sendAndTrack(ctx, p+" Nothing to cancel.")

	case timesheet.ActionStatus:
		switch {
		case s.jobRunning:
			return s.sendAndTrack(ctx, fmt.Sprintf("%s Still working on %s.", p, s.state.TimesheetJob))
		case s.state.TimesheetPending != nil:
			return s.sendAndTrack(ctx, fmt.Sprintf("%s A preview for %s is waiting for your Yes (or No to cancel).", p, monthLabel(s.state.TimesheetPending.Month)))
		case s.state.TimesheetLast != "":
			return s.sendAndTrack(ctx, fmt.Sprintf("%s Last run: %s", p, s.state.TimesheetLast))
		}
		return s.sendAndTrack(ctx, p+" No timesheet run yet. Send \"fill timesheet for <month>\".")

	case timesheet.ActionManual:
		if s.jobRunning && s.state.TimesheetJob == cmd.Month.Label() {
			return s.sendAndTrack(ctx, fmt.Sprintf("%s A fill for %s is running. Send this again when it's done.", p, cmd.Month.Label()))
		}
		msg, err := s.ts.SetManual(cmd.Date, cmd.Activities, cmd.Note)
		if err != nil {
			msg = fmt.Sprintf("%s Could not save %s: %s", p, cmd.Date, err)
		}
		return s.sendAndTrack(ctx, msg)
	}
	return nil
}

func (s *Scheduler) confirmPreview(ctx context.Context, m chat.Message) error {
	pend := s.state.TimesheetPending
	ym, err := timesheet.ParseYearMonth(pend.Month)
	if err != nil {
		s.state.TimesheetPending = nil
		return s.sendAndTrack(ctx, fmt.Sprintf("%s That preview can't be used (%s). Send the command again.", timesheet.MessagePrefix, err))
	}
	if s.jobRunning {
		return s.sendAndTrack(ctx, fmt.Sprintf("%s Already working on %s. Reply Yes again when it's done.", timesheet.MessagePrefix, s.state.TimesheetJob))
	}
	s.state.TimesheetPending = nil
	sender := pend.SenderID
	if sender == "" {
		sender = m.SenderName
	}
	s.startTimesheetJob(timesheet.Request{Month: ym, Confirmed: true, Overwrite: pend.Overwrite, SenderID: sender})
	return nil
}

// startTimesheetJob runs the job in a goroutine. Only events reach back into the Scheduler.
func (s *Scheduler) startTimesheetJob(req timesheet.Request) {
	parent := s.jobParent
	if parent == nil {
		parent = context.Background()
	}
	jctx, cancel := context.WithCancel(parent)
	s.jobRunning = true
	s.jobCancel = cancel
	s.state.TimesheetJob = req.Month.Label()
	runner, events := s.ts, s.events
	go func() {
		defer cancel()
		out := runner.Run(jctx, req, func(text string) { events <- tsEvent{text: text} })
		events <- tsEvent{done: true, outcome: out, req: req}
	}()
}

// drainTimesheet posts job progress and results, notices interrupted jobs, and expires
// old previews. It runs on the Tick goroutine.
func (s *Scheduler) drainTimesheet(ctx context.Context, localNow time.Time) error {
	for drained := false; !drained; {
		select {
		case ev := <-s.events:
			s.applyTimesheetEvent(ev, localNow)
		default:
			drained = true
		}
	}
	if s.state.TimesheetJob != "" && !s.jobRunning {
		s.outbox = append(s.outbox, fmt.Sprintf("%s The %s run was interrupted (the agent restarted). Send the command again; days already filled are skipped.", timesheet.MessagePrefix, s.state.TimesheetJob))
		s.state.TimesheetJob = ""
	}
	if p := s.state.TimesheetPending; p != nil && localNow.Sub(p.AskedAt) > PreviewExpiry {
		s.state.TimesheetPending = nil
		s.outbox = append(s.outbox, fmt.Sprintf("%s The %s preview expired without a reply, so nothing was filled. Send the command again when you're ready.", timesheet.MessagePrefix, monthLabel(p.Month)))
	}
	for len(s.outbox) > 0 {
		if err := s.sendAndTrack(ctx, s.outbox[0]); err != nil {
			return fmt.Errorf("post timesheet message: %w", err)
		}
		s.outbox = s.outbox[1:]
	}
	return nil
}

func (s *Scheduler) applyTimesheetEvent(ev tsEvent, localNow time.Time) {
	if !ev.done {
		s.outbox = append(s.outbox, ev.text)
		return
	}
	s.outbox = append(s.outbox, ev.outcome.Messages...)
	s.jobRunning = false
	s.jobCancel = nil
	s.state.TimesheetJob = ""
	if ev.outcome.Summary != "" {
		s.state.TimesheetLast = ev.outcome.Summary
	}
	if ev.outcome.AwaitingConfirm {
		s.state.TimesheetPending = &TimesheetPending{
			Month:     ev.req.Month.String(),
			Overwrite: ev.req.Overwrite,
			SenderID:  ev.req.SenderID,
			AskedAt:   localNow,
		}
	}
}

// timesheetPromptIsLatest reports whether the timesheet preview question was asked after
// any other open Yes/No question, so a plain Yes/No answers it (TS-14).
func (s *Scheduler) timesheetPromptIsLatest() bool {
	p := s.state.TimesheetPending
	if p == nil {
		return false
	}
	var other time.Time
	if s.state.PendingConfirmSlot != "" && s.state.PendingConfirmSentAt.After(other) {
		other = s.state.PendingConfirmSentAt
	}
	workingDayOpen := (s.state.WorkingDayPromptSent || s.state.MorningReaskSent || s.state.PausedDayReaskSent) && !s.state.WorkingDayConfirmed
	if workingDayOpen && s.state.WorkingDayPromptAt.After(other) {
		other = s.state.WorkingDayPromptAt
	}
	return p.AskedAt.After(other)
}

func parseYesNo(text string) (yes bool, ok bool) {
	clean := strings.Trim(strings.ToLower(strings.TrimSpace(text)), ".!?, ")
	switch clean {
	case "yes", "y", "yes please", "yep", "ok", "okay", "go ahead", "sure", "fill", "fill it", "proceed":
		return true, true
	case "no", "n", "nope", "cancel", "stop", "don't", "dont":
		return false, true
	}
	return false, false
}

func monthLabel(ym string) string {
	if parsed, err := timesheet.ParseYearMonth(ym); err == nil {
		return parsed.Label()
	}
	return ym
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
