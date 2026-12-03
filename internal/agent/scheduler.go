package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"algo-daily-status/internal/chat"
	"algo-daily-status/internal/status"
)

const (
	morningReaskHour   = 9
	morningReaskMinute = 30

	bodStartHour   = 10
	bodStartMinute = 0
	bodEndHour     = 10
	bodEndMinute   = 30
	bodSnoozeStep  = 10 * time.Minute

	noonHour        = 13
	noonMinute      = 0
	fallbackTimeout = 5 * time.Minute

	eodHour   = 18
	eodMinute = 30

	maxRecentMessages = 50
)

// State stores persistent daily workflow state so restarts never duplicate alerts or lose tasks.
type State struct {
	Date                 string        `json:"date"`
	PausedToday          bool          `json:"paused_today"`
	CarryForward         []status.Task `json:"carry_forward"`
	Tasks                []status.Task `json:"tasks"`
	SentMessageIDs       []string      `json:"sent_message_ids"`
	LastProcessedTime    time.Time     `json:"last_processed_time"`
	BODAlertsSent        int           `json:"bod_alerts_sent"`
	LastBODAlertTime     time.Time     `json:"last_bod_alert_time"`
	BODFinalized         bool          `json:"bod_finalized"`
	NoonPointerBuffer    []string      `json:"noon_pointer_buffer"`
	NoonAlertSent        bool          `json:"noon_alert_sent"`
	NoonAlertTime        time.Time     `json:"noon_alert_time"`
	NoonFinalized        bool          `json:"noon_finalized"`
	EODPointerBuffer     []string      `json:"eod_pointer_buffer"`
	EODAlertSent         bool          `json:"eod_alert_sent"`
	EODAlertTime         time.Time     `json:"eod_alert_time"`
	EODFinalized         bool          `json:"eod_finalized"`
	PendingConfirmSlot   status.Slot   `json:"pending_confirm_slot"`
	PendingConfirmTaskID string        `json:"pending_confirm_task_id"`
	PendingConfirmSentAt time.Time     `json:"pending_confirm_sent_at"`
	PendingDraftTasks    []status.Task `json:"pending_draft_tasks"`
	WorkingDayPromptSent bool          `json:"working_day_prompt_sent"`
	WorkingDayConfirmed  bool          `json:"working_day_confirmed"`
	NextDayPaused        bool          `json:"next_day_paused"`
	MorningReaskSent     bool          `json:"morning_reask_sent"`
	PausedDayReaskSent   bool          `json:"paused_day_reask_sent"`
	WorkingDayPromptAt   time.Time     `json:"working_day_prompt_at"`

	// Timesheet fill (see timesheet.go).
	TimesheetJob     string            `json:"timesheet_job,omitempty"`
	TimesheetPending *TimesheetPending `json:"timesheet_pending,omitempty"`
	TimesheetLast    string            `json:"timesheet_last,omitempty"`
}

// Options configures schedule windows, task parsing, and next-day confirmation behavior.
type Options struct {
	MorningHour        int
	MorningMinute      int
	BODWindowMinutes   int
	SnoozeStep         time.Duration
	NoonHour           int
	NoonMinute         int
	EODHour            int
	EODMinute          int
	FallbackTimeout    time.Duration
	DefaultPriority    status.Priority
	GrammarCheck       bool
	RephraseCheck      bool
	AskNextDaySchedule bool
}

// DefaultOptions returns the standard ALGO schedule and parsing options.
func DefaultOptions() Options {
	return Options{
		MorningHour:        bodStartHour,
		MorningMinute:      bodStartMinute,
		BODWindowMinutes:   30,
		SnoozeStep:         bodSnoozeStep,
		NoonHour:           noonHour,
		NoonMinute:         noonMinute,
		EODHour:            eodHour,
		EODMinute:          eodMinute,
		FallbackTimeout:    fallbackTimeout,
		DefaultPriority:    status.PriorityM,
		GrammarCheck:       true,
		RephraseCheck:      true,
		AskNextDaySchedule: true,
	}
}

// Scheduler drives the daily status workflow against a Google Chat Space.
type Scheduler struct {
	chatClient  chat.Client
	spaceID     string
	stateFile   string
	historyFile string
	loc         *time.Location
	logger      *slog.Logger
	opts        Options
	state       State

	statusLogDir string
	timesheetState
}

// NewScheduler creates a Scheduler and loads existing state if present.
func NewScheduler(
	chatClient chat.Client,
	spaceID string,
	stateFile string,
	historyFile string,
	loc *time.Location,
	logger *slog.Logger,
) (*Scheduler, error) {
	if chatClient == nil {
		return nil, errors.New("chatClient is required")
	}
	if !strings.HasPrefix(spaceID, "spaces/") {
		return nil, fmt.Errorf("invalid spaceID %q", spaceID)
	}
	if loc == nil {
		return nil, errors.New("location is required")
	}
	if logger == nil {
		logger = slog.Default()
	}

	s := &Scheduler{
		chatClient:     chatClient,
		spaceID:        spaceID,
		stateFile:      stateFile,
		historyFile:    historyFile,
		loc:            loc,
		logger:         logger,
		opts:           DefaultOptions(),
		timesheetState: newTimesheetState(),
	}
	if err := s.loadState(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load state: %w", err)
	}
	return s, nil
}

// SetOptions overrides the scheduler's configurable schedule and parsing options.
func (s *Scheduler) SetOptions(opts Options) {
	if opts.SnoozeStep <= 0 {
		opts.SnoozeStep = bodSnoozeStep
	}
	if opts.FallbackTimeout <= 0 {
		opts.FallbackTimeout = fallbackTimeout
	}
	if opts.BODWindowMinutes <= 0 {
		opts.BODWindowMinutes = 30
	}
	if opts.DefaultPriority == "" {
		opts.DefaultPriority = status.PriorityM
	}
	s.opts = opts
}

// SetLastProcessedTime sets the message cursor so messages before t are ignored.
func (s *Scheduler) SetLastProcessedTime(t time.Time) {
	s.state.LastProcessedTime = t
}

// Tick evaluates incoming Space messages and scheduled time windows for the given timestamp.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) error {
	localNow := now.In(s.loc)
	today := localNow.Format("2006-01-02")

	if s.state.Date != today {
		s.rolloverDay(today, localNow)
		if err := s.saveState(); err != nil {
			return err
		}
	}

	if err := s.drainTimesheet(ctx, localNow); err != nil {
		return err
	}

	msgs, err := s.chatClient.ListMessages(ctx, s.spaceID, maxRecentMessages)
	if err != nil {
		return fmt.Errorf("poll messages: %w", err)
	}

	if err := s.processIncoming(ctx, localNow, msgs); err != nil {
		return err
	}

	if err := s.evaluateSchedule(ctx, localNow); err != nil {
		return err
	}

	return s.saveState()
}

func (s *Scheduler) rolloverDay(today string, localNow time.Time) {
	paused := s.state.NextDayPaused
	sentIDs := s.state.SentMessageIDs
	if len(sentIDs) > 200 {
		sentIDs = sentIDs[len(sentIDs)-200:]
	}
	lastProc := s.state.LastProcessedTime
	if lastProc.IsZero() {
		lastProc = timeAt(localNow, 0, 0)
	}
	unansweredYesterday := s.state.WorkingDayPromptSent && !s.state.WorkingDayConfirmed
	var carryForward []status.Task
	for _, t := range s.state.Tasks {
		if t.Status != status.StatusCMP && t.Status != status.StatusCAN {
			carryForward = append(carryForward, t)
		}
	}

	s.state = State{
		Date:                 today,
		PausedToday:          paused,
		CarryForward:         carryForward,
		SentMessageIDs:       sentIDs,
		LastProcessedTime:    lastProc,
		WorkingDayPromptSent: unansweredYesterday,
		WorkingDayPromptAt:   s.state.WorkingDayPromptAt,
		TimesheetJob:         s.state.TimesheetJob,
		TimesheetPending:     s.state.TimesheetPending,
		TimesheetLast:        s.state.TimesheetLast,
	}
}

func (s *Scheduler) processIncoming(ctx context.Context, localNow time.Time, msgs []chat.Message) error {
	for _, m := range msgs {
		if s.isOwnMessage(m.Name) || strings.EqualFold(m.SenderType, "BOT") || isAgentText(m.Text) {
			continue
		}
		if !m.CreateTime.After(s.state.LastProcessedTime) {
			continue
		}
		s.state.LastProcessedTime = m.CreateTime
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}

		// Timesheet commands and the Yes/No after a timesheet preview come first, so they
		// are never read as task pointers and they also work on paused days (TS-01).
		if handled, err := s.handleTimesheet(ctx, localNow, m, text); handled {
			if err != nil {
				return err
			}
			continue
		}

		// Handle completion confirmation for a previously open IP task before posting NOON/EOD.
		if s.state.PendingConfirmSlot != "" {
			if completed, ok := status.ParseCompletionReply(text); ok {
				if err := s.completePendingConfirmation(ctx, localNow, completed); err != nil {
					return err
				}
				continue
			}
		}

		// Handle working-day confirmation if waiting for a Yes/No answer.
		if (s.state.WorkingDayPromptSent || s.state.MorningReaskSent || s.state.PausedDayReaskSent) && !s.state.WorkingDayConfirmed {
			if isWorking, ok := status.ParseWorkingDayReply(text); ok {
				s.state.WorkingDayConfirmed = true
				s.state.NextDayPaused = !isWorking
				dayWord := "tomorrow"
				if s.state.MorningReaskSent {
					dayWord = "today"
				}
				ack := fmt.Sprintf("Confirmed: %s is a working day. Scheduled status reminders will continue.", dayWord)
				if !isWorking {
					ack = fmt.Sprintf("Confirmed: %s is marked as a non-working day. Status reminders will be paused, and I will check in after 6:30 PM.", dayWord)
				}
				if err := s.sendAndTrack(ctx, ack); err != nil {
					return err
				}
				continue
			}
		}

		// Never treat a bare Yes/No reply as a task pointer.
		if _, isYesNo := status.ParseWorkingDayReply(text); isYesNo {
			continue
		}

		if s.state.PausedToday {
			continue
		}

		if !s.state.BODFinalized {
			if err := s.finalizeBODFromInput(ctx, localNow, text); err != nil {
				s.logger.Warn("ignored non-task message before BOD", "err", err)
			}
			continue
		}

		if !s.state.NoonFinalized {
			if s.state.NoonAlertSent {
				s.state.NoonPointerBuffer = append(s.state.NoonPointerBuffer, text)
				if err := s.finalizeNOON(ctx, localNow); err != nil {
					return err
				}
			} else {
				s.state.NoonPointerBuffer = append(s.state.NoonPointerBuffer, text)
			}
			continue
		}

		if !s.state.EODFinalized {
			if s.state.EODAlertSent {
				s.state.EODPointerBuffer = append(s.state.EODPointerBuffer, text)
				if err := s.finalizeEOD(ctx, localNow); err != nil {
					return err
				}
			} else {
				s.state.EODPointerBuffer = append(s.state.EODPointerBuffer, text)
			}
		}
	}
	return nil
}

func (s *Scheduler) evaluateSchedule(ctx context.Context, localNow time.Time) error {
	// 1. If yesterday's working-day question was unanswered, ask again at 09:30 AM.
	if s.state.WorkingDayPromptSent && !s.state.WorkingDayConfirmed && !s.state.MorningReaskSent {
		reaskAt := timeAt(localNow, morningReaskHour, morningReaskMinute)
		if !localNow.Before(reaskAt) {
			s.state.MorningReaskSent = true
			s.state.WorkingDayPromptAt = localNow
			if err := s.sendAndTrack(ctx, "Good morning! Yesterday's confirmation was missed — is today a working day? Please reply Yes or No."); err != nil {
				return err
			}
		}
	}

	// 2. If today is paused (non-working day), ask after 6:30 PM whether tomorrow is a working day.
	if s.state.PausedToday {
		eodAt := timeAt(localNow, eodHour, eodMinute)
		if !s.state.PausedDayReaskSent && !localNow.Before(eodAt) {
			s.state.PausedDayReaskSent = true
			s.state.WorkingDayPromptSent = true
			s.state.WorkingDayPromptAt = localNow
			s.state.WorkingDayConfirmed = false
			if err := s.sendAndTrack(ctx, "Checking in: is tomorrow a working day for you? Please reply Yes or No."); err != nil {
				return err
			}
		}
		return nil
	}

	// 3. BOD window: MorningTime to MorningTime+30m, configurable snooze until user replies.
	bodStart := timeAt(localNow, s.opts.MorningHour, s.opts.MorningMinute)
	bodEnd := bodStart.Add(time.Duration(s.opts.BODWindowMinutes) * time.Minute)
	if !s.state.BODFinalized && !localNow.Before(bodStart) && !localNow.After(bodEnd) {
		if s.state.BODAlertsSent == 0 || localNow.Sub(s.state.LastBODAlertTime) >= s.opts.SnoozeStep {
			s.state.BODAlertsSent++
			s.state.LastBODAlertTime = localNow
			msg := s.buildBODReminder(localNow)
			if err := s.sendAndTrack(ctx, msg); err != nil {
				return err
			}
		}
	}

	// 4. Noon window: compile pointers, or alert + configurable fallback.
	noonAt := timeAt(localNow, s.opts.NoonHour, s.opts.NoonMinute)
	if !s.state.NoonFinalized && !localNow.Before(noonAt) {
		if s.state.PendingConfirmSlot == status.SlotNOON {
			if localNow.Sub(s.state.PendingConfirmSentAt) >= s.opts.FallbackTimeout {
				return s.completePendingConfirmation(ctx, localNow, false)
			}
			return nil
		}
		if len(s.state.NoonPointerBuffer) > 0 {
			return s.finalizeNOON(ctx, localNow)
		}
		if !s.state.NoonAlertSent {
			s.state.NoonAlertSent = true
			s.state.NoonAlertTime = localNow
			msg := fmt.Sprintf("NOON Status Alert (%s | %s): Please share your midday progress pointers. If no reply is received within %d minutes, I will adapt your BOD status into the NOON format.", noonAt.Format("03:04 PM"), localNow.Format("02-Jan-2006"), int(s.opts.FallbackTimeout.Minutes()))
			return s.sendAndTrack(ctx, msg)
		}
		if localNow.Sub(s.state.NoonAlertTime) >= s.opts.FallbackTimeout {
			return s.finalizeNOONFallback(ctx, localNow)
		}
	}

	// 5. EOD window: compile pointers, or alert + configurable fallback.
	eodAt := timeAt(localNow, s.opts.EODHour, s.opts.EODMinute)
	if !s.state.EODFinalized && !localNow.Before(eodAt) {
		if s.state.PendingConfirmSlot == status.SlotEOD {
			if localNow.Sub(s.state.PendingConfirmSentAt) >= s.opts.FallbackTimeout {
				return s.completePendingConfirmation(ctx, localNow, false)
			}
			return nil
		}
		if len(s.state.EODPointerBuffer) > 0 {
			if err := s.finalizeEOD(ctx, localNow); err != nil {
				return err
			}
		} else if !s.state.EODAlertSent {
			s.state.EODAlertSent = true
			s.state.EODAlertTime = localNow
			msg := fmt.Sprintf("EOD Status Alert (%s | %s): Please share your end-of-day pointers. If no reply is received within %d minutes, I will carry forward your NOON status into the EOD format.", eodAt.Format("03:04 PM"), localNow.Format("02-Jan-2006"), int(s.opts.FallbackTimeout.Minutes()))
			return s.sendAndTrack(ctx, msg)
		} else if localNow.Sub(s.state.EODAlertTime) >= s.opts.FallbackTimeout {
			if err := s.finalizeEODFallback(ctx, localNow); err != nil {
				return err
			}
		}
	}

	// 6. After EOD is finalized, ask whether tomorrow is a working day (if enabled).
	if s.state.EODFinalized && s.opts.AskNextDaySchedule && !s.state.WorkingDayPromptSent {
		s.state.WorkingDayPromptSent = true
		s.state.WorkingDayPromptAt = localNow
		s.state.WorkingDayConfirmed = false
		return s.sendAndTrack(ctx, "EOD status finalized. Is tomorrow a working day for you? Please reply Yes or No.")
	}

	return nil
}

func (s *Scheduler) parseOpts(defStatus status.TaskStatus, markNW bool) status.ParseOptions {
	return status.ParseOptions{
		DefaultStatus:   defStatus,
		DefaultPriority: s.opts.DefaultPriority,
		MarkNewWork:     markNW,
		GrammarCheck:    s.opts.GrammarCheck,
		RephraseCheck:   s.opts.RephraseCheck,
	}
}

func (s *Scheduler) finalizeBODFromInput(ctx context.Context, localNow time.Time, raw string) error {
	tasks, err := status.ParsePointersWithOptions(raw, nil, s.parseOpts(status.StatusNS, false))
	if err != nil {
		return err
	}
	tasks = status.ReorderBODWithIPFirst(tasks)
	formatted, err := status.FormatBOD(localNow, tasks, "", "", "", "")
	if err != nil {
		return err
	}
	if err := s.sendAndTrack(ctx, formatted); err != nil {
		return err
	}
	if err := s.recordStatus(localNow, status.SlotBOD, formatted, tasks); err != nil {
		return err
	}
	s.state.Tasks = tasks
	s.state.BODFinalized = true
	return nil
}

func (s *Scheduler) finalizeNOON(ctx context.Context, localNow time.Time) error {
	combined := strings.Join(s.state.NoonPointerBuffer, "\n")
	prevIP, hasOpenIP := s.findOpenIPTask()
	tasks, err := status.ParsePointersWithOptions(combined, s.state.Tasks, s.parseOpts(status.StatusIP, true))
	if err != nil {
		return err
	}
	if hasOpenIP && !strings.Contains(strings.ToUpper(combined), prevIP.ID) {
		return s.askOpenTaskCompletion(ctx, localNow, status.SlotNOON, prevIP, tasks)
	}
	return s.publishNOON(ctx, localNow, tasks)
}

func (s *Scheduler) publishNOON(ctx context.Context, localNow time.Time, tasks []status.Task) error {
	formatted, err := status.FormatNOON(localNow, tasks, "", "", "Continue pending BOD and New Work items.")
	if err != nil {
		return err
	}
	if err := s.sendAndTrack(ctx, formatted); err != nil {
		return err
	}
	if err := s.recordStatus(localNow, status.SlotNOON, formatted, tasks); err != nil {
		return err
	}
	s.state.Tasks = tasks
	s.state.NoonFinalized = true
	return nil
}

func (s *Scheduler) finalizeNOONFallback(ctx context.Context, localNow time.Time) error {
	if len(s.state.Tasks) == 0 {
		s.state.NoonFinalized = true
		return s.sendAndTrack(ctx, fmt.Sprintf("NOON | Date: %s\nAgainst BOD:\nNO TASK ASSIGNED – AVAILABLE FOR ALLOCATION.\nNW (New Work):\nNone\nDEV (Deviations):\nNone\nBLK (Blockers):\nNone\nRPL (Revised Plan):\nNone", localNow.Format("02-Jan-2006")))
	}
	formatted, err := status.FormatNOON(localNow, s.state.Tasks, "", "", "Continue planned BOD tasks.")
	if err != nil {
		return err
	}
	if err := s.sendAndTrack(ctx, formatted); err != nil {
		return err
	}
	if err := s.recordStatus(localNow, status.SlotNOON, formatted, s.state.Tasks); err != nil {
		return err
	}
	s.state.NoonFinalized = true
	return nil
}

func (s *Scheduler) finalizeEOD(ctx context.Context, localNow time.Time) error {
	combined := strings.Join(s.state.EODPointerBuffer, "\n")
	prevIP, hasOpenIP := s.findOpenIPTask()
	tasks, err := status.ParsePointersWithOptions(combined, s.state.Tasks, s.parseOpts(status.StatusCMP, true))
	if err != nil {
		return err
	}
	if hasOpenIP && !strings.Contains(strings.ToUpper(combined), prevIP.ID) {
		return s.askOpenTaskCompletion(ctx, localNow, status.SlotEOD, prevIP, tasks)
	}
	return s.publishEOD(ctx, localNow, tasks)
}

func (s *Scheduler) publishEOD(ctx context.Context, localNow time.Time, tasks []status.Task) error {
	formatted, err := status.FormatEOD(localNow, tasks, "", "", "Review pending carry-forward tasks.")
	if err != nil {
		return err
	}
	if err := s.sendAndTrack(ctx, formatted); err != nil {
		return err
	}
	if err := s.recordStatus(localNow, status.SlotEOD, formatted, tasks); err != nil {
		return err
	}
	s.state.Tasks = tasks
	s.state.EODFinalized = true
	return nil
}

func (s *Scheduler) findOpenIPTask() (status.Task, bool) {
	for _, t := range s.state.Tasks {
		if t.Status == status.StatusIP {
			return t, true
		}
	}
	return status.Task{}, false
}

func (s *Scheduler) askOpenTaskCompletion(ctx context.Context, localNow time.Time, slot status.Slot, prevIP status.Task, draft []status.Task) error {
	s.state.PendingConfirmSlot = slot
	s.state.PendingConfirmTaskID = prevIP.ID
	s.state.PendingConfirmSentAt = localNow
	s.state.PendingDraftTasks = draft
	msg := fmt.Sprintf("Before I post your %s status: is your previously open task [%s] (%s) completed? Please reply Yes (CMP) or No (DEF/paused).", slot, prevIP.ID, prevIP.Description)
	return s.sendAndTrack(ctx, msg)
}

func (s *Scheduler) completePendingConfirmation(ctx context.Context, localNow time.Time, completed bool) error {
	slot := s.state.PendingConfirmSlot
	taskID := s.state.PendingConfirmTaskID
	tasks := s.state.PendingDraftTasks

	for i := range tasks {
		if tasks[i].ID == taskID {
			if completed {
				tasks[i].Status = status.StatusCMP
			} else {
				tasks[i].Status = status.StatusDEF
			}
			break
		}
	}

	s.state.PendingConfirmSlot = ""
	s.state.PendingConfirmTaskID = ""
	s.state.PendingConfirmSentAt = time.Time{}
	s.state.PendingDraftTasks = nil

	switch slot {
	case status.SlotNOON:
		return s.publishNOON(ctx, localNow, tasks)
	case status.SlotEOD:
		return s.publishEOD(ctx, localNow, tasks)
	default:
		return fmt.Errorf("unexpected pending confirmation slot %q", slot)
	}
}

func (s *Scheduler) finalizeEODFallback(ctx context.Context, localNow time.Time) error {
	if len(s.state.Tasks) == 0 {
		s.state.EODFinalized = true
		return s.sendAndTrack(ctx, fmt.Sprintf("EOD | Date: %s\nAgainst BOD:\nNO TASK ASSIGNED – AVAILABLE FOR ALLOCATION.\nNW (New Work Completed):\nNone\nCF (Carry Forward):\nNone\nBLK (Blockers):\nNone\nTomorrow's Focus:\nNone", localNow.Format("02-Jan-2006")))
	}
	formatted, err := status.FormatEOD(localNow, s.state.Tasks, "", "", "Continue pending carry-forward tasks on next working day.")
	if err != nil {
		return err
	}
	if err := s.sendAndTrack(ctx, formatted); err != nil {
		return err
	}
	if err := s.recordStatus(localNow, status.SlotEOD, formatted, s.state.Tasks); err != nil {
		return err
	}
	s.state.EODFinalized = true
	return nil
}

func (s *Scheduler) sendAndTrack(ctx context.Context, text string) error {
	msg, err := s.chatClient.SendMessage(ctx, s.spaceID, text)
	if err != nil {
		return err
	}
	if msg.Name != "" {
		s.state.SentMessageIDs = append(s.state.SentMessageIDs, msg.Name)
	}
	return nil
}

func (s *Scheduler) isOwnMessage(name string) bool {
	if name == "" {
		return false
	}
	for _, id := range s.state.SentMessageIDs {
		if id == name {
			return true
		}
	}
	return false
}

func (s *Scheduler) loadState() error {
	if strings.TrimSpace(s.stateFile) == "" {
		return nil
	}
	data, err := os.ReadFile(s.stateFile)
	if err != nil {
		return err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("decode %s: %w", s.stateFile, err)
	}
	s.state = st
	return nil
}

func (s *Scheduler) saveState() error {
	if strings.TrimSpace(s.stateFile) == "" {
		return nil
	}
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	tmp := s.stateFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return fmt.Errorf("write temp state: %w", err)
	}
	if err := os.Rename(tmp, s.stateFile); err != nil {
		return fmt.Errorf("rename state: %w", err)
	}
	return nil
}

func (s *Scheduler) buildBODReminder(localNow time.Time) string {
	msg := fmt.Sprintf("BOD Status Reminder (%s | %s): Please share your task pointers for today (put IP in front of the task you are currently working on) so I can format and log your BOD status.", localNow.Format("03:04 PM"), localNow.Format("02-Jan-2006"))

	var cfItems []string
	for _, t := range s.state.CarryForward {
		cfItems = append(cfItems, fmt.Sprintf("[%s] – %s (%s)", t.ID, t.Description, t.Status))
	}
	if len(cfItems) == 0 && s.historyFile != "" {
		if histCF, err := status.ExtractLatestCarryForward(s.historyFile); err == nil {
			cfItems = histCF
		}
	}
	if len(cfItems) > 0 {
		msg += "\nCarry Forward from previous day:\n" + strings.Join(cfItems, "\n")
	}
	return msg
}

func isAgentText(text string) bool {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range []string{
		"BOD | Date:",
		"NOON | Date:",
		"EOD | Date:",
		"BOD Status Reminder",
		"NOON Status Alert",
		"EOD Status Alert",
		"Before I post your",
		"EOD status finalized",
		"Good morning!",
		"Checking in:",
		"Confirmed:",
		"Timesheet |",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func timeAt(base time.Time, hour, minute int) time.Time {
	return time.Date(base.Year(), base.Month(), base.Day(), hour, minute, 0, 0, base.Location())
}
