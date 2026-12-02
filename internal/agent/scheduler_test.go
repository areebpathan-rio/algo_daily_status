package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"algo-daily-status/internal/chat"
)

type fakeChatClient struct {
	messages []chat.Message
	sent     []string
	nextID   int
}

func (f *fakeChatClient) ListMessages(_ context.Context, _ string, _ int) ([]chat.Message, error) {
	out := make([]chat.Message, len(f.messages))
	copy(out, f.messages)
	return out, nil
}

func (f *fakeChatClient) SendMessage(_ context.Context, spaceID string, text string) (chat.Message, error) {
	f.nextID++
	msg := chat.Message{
		Name:       fmt.Sprintf("%s/messages/bot-%d", spaceID, f.nextID),
		Text:       text,
		CreateTime: time.Now(),
		SenderType: "HUMAN",
	}
	f.messages = append(f.messages, msg)
	f.sent = append(f.sent, text)
	return msg, nil
}

func (f *fakeChatClient) pushUserMessage(spaceID string, ts time.Time, text string) {
	f.nextID++
	f.messages = append(f.messages, chat.Message{
		Name:       fmt.Sprintf("%s/messages/user-%d", spaceID, f.nextID),
		Text:       text,
		CreateTime: ts,
		SenderType: "HUMAN",
	})
}

func newTestScheduler(t *testing.T) (*Scheduler, *fakeChatClient, *time.Location) {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	tmp := t.TempDir()
	fc := &fakeChatClient{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sched, err := NewScheduler(
		fc,
		"spaces/AAQANHyHZ4w",
		filepath.Join(tmp, "state.json"),
		filepath.Join(tmp, "history.md"),
		loc,
		logger,
	)
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	return sched, fc, loc
}

func TestSTAT04_BOD10MinSnoozeStopsOnReply(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	ctx := context.Background()
	day := func(h, m int) time.Time { return time.Date(2026, 11, 25, h, m, 0, 0, loc) }

	if err := sched.Tick(ctx, day(10, 0)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day(10, 5)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day(10, 10)); err != nil {
		t.Fatal(err)
	}
	if len(fc.sent) != 2 {
		t.Fatalf("expected 2 BOD snooze alerts (10:00 and 10:10), got %d", len(fc.sent))
	}

	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(10, 12), "- Excel working (IP)\n- Qubefini testing")
	if err := sched.Tick(ctx, day(10, 13)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day(10, 20)); err != nil {
		t.Fatal(err)
	}

	if len(fc.sent) != 3 {
		t.Fatalf("expected BOD formatted message and no further snoozes, got %d total sent", len(fc.sent))
	}
	if !strings.HasPrefix(fc.sent[2], "BOD | Date: 25-Nov-2026") {
		t.Fatalf("expected BOD formatted output, got:\n%s", fc.sent[2])
	}
}

func TestSTAT05_STAT06_NoonCompileAnd5MinFallback(t *testing.T) {
	// Case A: user posts pointers between BOD and 13:00 -> compiled at 13:00 with no alert.
	sched, fc, loc := newTestScheduler(t)
	ctx := context.Background()
	day := func(h, m int) time.Time { return time.Date(2026, 11, 25, h, m, 0, 0, loc) }

	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(10, 2), "- Industrial MSL Excel (IP)")
	if err := sched.Tick(ctx, day(10, 3)); err != nil {
		t.Fatal(err)
	}
	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(11, 30), "- Analysing Inventory Load Excel (IP)")
	if err := sched.Tick(ctx, day(11, 31)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day(13, 0)); err != nil {
		t.Fatal(err)
	}
	last := fc.sent[len(fc.sent)-1]
	if !strings.Contains(last, "Before I post your NOON status") {
		t.Fatalf("expected open-task completion prompt at 13:00, got:\n%s", last)
	}
	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(13, 1), "Yes")
	if err := sched.Tick(ctx, day(13, 2)); err != nil {
		t.Fatal(err)
	}
	last = fc.sent[len(fc.sent)-1]
	if !strings.HasPrefix(last, "NOON | Date: 25-Nov-2026") || !strings.Contains(last, "[T1] – Industrial MSL Excel – CMP") || !strings.Contains(last, "Inventory Load Excel") {
		t.Fatalf("expected compiled NOON status with T1=CMP, got:\n%s", last)
	}

	// Case B: no pointers by 13:00 -> alert at 13:00, fallback at 13:05.
	sched2, fc2, _ := newTestScheduler(t)
	fc2.pushUserMessage("spaces/AAQANHyHZ4w", day(10, 2), "- Industrial MSL Excel (IP)")
	if err := sched2.Tick(ctx, day(10, 3)); err != nil {
		t.Fatal(err)
	}
	if err := sched2.Tick(ctx, day(13, 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fc2.sent[len(fc2.sent)-1], "NOON Status Alert") {
		t.Fatalf("expected NOON alert at 13:00, got:\n%s", fc2.sent[len(fc2.sent)-1])
	}
	if err := sched2.Tick(ctx, day(13, 5)); err != nil {
		t.Fatal(err)
	}
	last2 := fc2.sent[len(fc2.sent)-1]
	if !strings.HasPrefix(last2, "NOON | Date: 25-Nov-2026") {
		t.Fatalf("expected NOON fallback at 13:05, got:\n%s", last2)
	}
}

func TestSTAT07_STAT08_STAT09_STAT10_STAT11_EODAndWorkingDayFlow(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	ctx := context.Background()
	day1 := func(h, m int) time.Time { return time.Date(2026, 11, 25, h, m, 0, 0, loc) }
	day2 := func(h, m int) time.Time { return time.Date(2026, 11, 26, h, m, 0, 0, loc) }

	fc.pushUserMessage("spaces/AAQANHyHZ4w", day1(10, 1), "- Industrial MSL Excel (IP)")
	if err := sched.Tick(ctx, day1(10, 2)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day1(13, 0)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day1(13, 5)); err != nil {
		t.Fatal(err)
	}
	// EOD alert at 18:30, then fallback at 18:35 + working-day prompt.
	if err := sched.Tick(ctx, day1(18, 30)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day1(18, 35)); err != nil {
		t.Fatal(err)
	}

	gotEOD := false
	gotWorkingPrompt := false
	for _, s := range fc.sent {
		if strings.HasPrefix(s, "EOD | Date: 25-Nov-2026") {
			gotEOD = true
		}
		if strings.Contains(s, "Is tomorrow a working day") {
			gotWorkingPrompt = true
		}
	}
	if !gotEOD || !gotWorkingPrompt {
		t.Fatalf("expected EOD and working-day prompt, sent=%v", fc.sent)
	}

	// STAT-11: Unanswered -> next morning at 09:30 asks again.
	before := len(fc.sent)
	if err := sched.Tick(ctx, day2(9, 30)); err != nil {
		t.Fatal(err)
	}
	if len(fc.sent) != before+1 || !strings.Contains(fc.sent[len(fc.sent)-1], "is today a working day") {
		t.Fatalf("expected 09:30 re-ask, got: %v", fc.sent[before:])
	}

	// STAT-10: Reply "No" pauses tomorrow (day3) and asks after 18:30 on day2.
	fc.pushUserMessage("spaces/AAQANHyHZ4w", day2(18, 40), "No")
	if err := sched.Tick(ctx, day2(18, 41)); err != nil {
		t.Fatal(err)
	}
	day3 := func(h, m int) time.Time { return time.Date(2026, 11, 27, h, m, 0, 0, loc) }
	beforeDay3 := len(fc.sent)
	if err := sched.Tick(ctx, day3(10, 10)); err != nil {
		t.Fatal(err)
	}
	if len(fc.sent) != beforeDay3 {
		t.Fatalf("expected no BOD alerts on paused day, got: %v", fc.sent[beforeDay3:])
	}
	if err := sched.Tick(ctx, day3(18, 30)); err != nil {
		t.Fatal(err)
	}
	if len(fc.sent) != beforeDay3+1 || !strings.Contains(fc.sent[len(fc.sent)-1], "is tomorrow a working day") {
		t.Fatalf("expected paused-day 18:30 check-in, got: %v", fc.sent[beforeDay3:])
	}
}

func TestSTAT13_AsksBeforePostingIfPreviousOpenTaskCompleted(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	ctx := context.Background()
	day := func(h, m int) time.Time { return time.Date(2026, 11, 25, h, m, 0, 0, loc) }

	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(10, 1), "- Industrial MSL Excel (IP)")
	if err := sched.Tick(ctx, day(10, 2)); err != nil {
		t.Fatal(err)
	}
	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(11, 30), "- Inventory Load Excel (IP)")
	if err := sched.Tick(ctx, day(11, 31)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day(13, 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fc.sent[len(fc.sent)-1], "Before I post your NOON status: is your previously open task [T1]") {
		t.Fatalf("expected completion question before NOON, got: %s", fc.sent[len(fc.sent)-1])
	}
	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(13, 1), "No")
	if err := sched.Tick(ctx, day(13, 2)); err != nil {
		t.Fatal(err)
	}
	last := fc.sent[len(fc.sent)-1]
	if !strings.HasPrefix(last, "NOON | Date: 25-Nov-2026") || !strings.Contains(last, "[T1] – Industrial MSL Excel – DEF") {
		t.Fatalf("expected NOON status with T1=DEF, got:\n%s", last)
	}
}

func TestSTAT14_BODReminderIncludesCarryForward(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	ctx := context.Background()
	day1 := func(h, m int) time.Time { return time.Date(2026, 11, 25, h, m, 0, 0, loc) }
	day2 := func(h, m int) time.Time { return time.Date(2026, 11, 26, h, m, 0, 0, loc) }

	fc.pushUserMessage("spaces/AAQANHyHZ4w", day1(10, 1), "- Pending carry task (IP)")
	if err := sched.Tick(ctx, day1(10, 2)); err != nil {
		t.Fatal(err)
	}
	// Roll over to day 2 at 10:00 AM -> BOD reminder should list T1 under Carry Forward.
	if err := sched.Tick(ctx, day2(10, 0)); err != nil {
		t.Fatal(err)
	}
	last := fc.sent[len(fc.sent)-1]
	if !strings.Contains(last, "Carry Forward from previous day:") || !strings.Contains(last, "Pending carry task") {
		t.Fatalf("expected Carry Forward in BOD reminder, got:\n%s", last)
	}
}

func TestSTAT12_IgnoresBotAndAgentMessages(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	ctx := context.Background()
	day := func(h, m int) time.Time { return time.Date(2026, 11, 26, h, m, 0, 0, loc) }

	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(10, 1), "- Create TM1 diagram (IP)\n- Update MSL logic")
	if err := sched.Tick(ctx, day(10, 2)); err != nil {
		t.Fatal(err)
	}
	// Simulate webhook bot posting BOD message back into Space.
	fc.messages = append(fc.messages, chat.Message{
		Name:       "spaces/AAQANHyHZ4w/messages/webhook-99",
		Text:       "BOD | Date: 26-Nov-2026\nPlanned Work:\n[T1] – Create TM1 diagram – IP – M\nCF (Carry Forward):\n[T2] – Update MSL logic – NS – M",
		CreateTime: day(10, 3),
		SenderType: "BOT",
	})
	if err := sched.Tick(ctx, day(13, 0)); err != nil {
		t.Fatal(err)
	}
	last := fc.sent[len(fc.sent)-1]
	if !strings.Contains(last, "NOON Status Alert") {
		t.Fatalf("expected NOON Status Alert (bot BOD message must be ignored), got:\n%s", last)
	}
}

func TestPORT05_PORT06_CustomScheduleAndSkipNextDayPrompt(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	opts := DefaultOptions()
	opts.MorningHour = 9
	opts.MorningMinute = 15
	opts.SnoozeStep = 5 * time.Minute
	opts.NoonHour = 12
	opts.NoonMinute = 30
	opts.EODHour = 18
	opts.EODMinute = 0
	opts.FallbackTimeout = 3 * time.Minute
	opts.AskNextDaySchedule = false
	sched.SetOptions(opts)

	ctx := context.Background()
	day := func(h, m int) time.Time { return time.Date(2026, 12, 2, h, m, 0, 0, loc) }

	if err := sched.Tick(ctx, day(9, 15)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day(9, 20)); err != nil {
		t.Fatal(err)
	}
	if len(fc.sent) != 2 {
		t.Fatalf("expected 2 custom BOD snooze alerts (9:15 and 9:20), got %d", len(fc.sent))
	}

	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(9, 21), "- Custom task (IP)")
	if err := sched.Tick(ctx, day(9, 22)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day(18, 0)); err != nil {
		t.Fatal(err)
	}
	if err := sched.Tick(ctx, day(18, 3)); err != nil {
		t.Fatal(err)
	}
	for _, s := range fc.sent {
		if strings.Contains(s, "Is tomorrow a working day") {
			t.Fatalf("unexpected working-day prompt when AskNextDaySchedule=false: %s", s)
		}
	}
}

func TestSTAT12_IgnoresBareYesNoAsBODTask(t *testing.T) {
	sched, fc, loc := newTestScheduler(t)
	ctx := context.Background()
	day := func(h, m int) time.Time { return time.Date(2026, 12, 3, h, m, 0, 0, loc) }

	fc.pushUserMessage("spaces/AAQANHyHZ4w", day(9, 31), "Yes")
	if err := sched.Tick(ctx, day(9, 32)); err != nil {
		t.Fatal(err)
	}
	for _, s := range fc.sent {
		if strings.HasPrefix(s, "BOD | Date:") {
			t.Fatalf("bare Yes must not be treated as a BOD task: %s", s)
		}
	}
}
