package status

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Slot represents a daily status reporting window.
type Slot string

const (
	SlotBOD  Slot = "BOD"
	SlotNOON Slot = "NOON"
	SlotEOD  Slot = "EOD"
)

// TaskStatus represents the standard status codes in ALGO_Daily_Status.txt.
type TaskStatus string

const (
	StatusNS  TaskStatus = "NS"
	StatusIP  TaskStatus = "IP"
	StatusCMP TaskStatus = "CMP"
	StatusBLK TaskStatus = "BLK"
	StatusDEF TaskStatus = "DEF"
	StatusCAN TaskStatus = "CAN"
)

// Priority represents task priority (H/M/L).
type Priority string

const (
	PriorityH Priority = "H"
	PriorityM Priority = "M"
	PriorityL Priority = "L"
)

// Task holds a single tracked work item for the day.
type Task struct {
	ID              string     `json:"id"`
	Description     string     `json:"description"`
	ExpectedOutcome string     `json:"expected_outcome"`
	ActualOutcome   string     `json:"actual_outcome"`
	Status          TaskStatus `json:"status"`
	Priority        Priority   `json:"priority"`
	IsNewWork       bool       `json:"is_new_work"`
}

var (
	taskIDPattern   = regexp.MustCompile(`(?i)^\[?(T\d+)\]?\s*[-–:]\s*(.+)$`)
	statusTagPrefix = regexp.MustCompile(`(?i)^(?:\((NS|IP|CMP|BLK|DEF|CAN)\)|(NS|IP|CMP|BLK|DEF|CAN)(?:\s*[-–:]|\s+))\s*(.+)$`)
	statusTagSuffix = regexp.MustCompile(`(?i)(?:\((NS|IP|CMP|BLK|DEF|CAN)\)|[-–:]\s*(NS|IP|CMP|BLK|DEF|CAN))\s*$`)
	prioTagSuffix   = regexp.MustCompile(`(?i)\((H|M|L)\)\s*$`)
)

// ValidateSlot ensures the reporting slot is a known constant.
func ValidateSlot(s Slot) error {
	switch s {
	case SlotBOD, SlotNOON, SlotEOD:
		return nil
	default:
		return fmt.Errorf("unknown slot %q", s)
	}
}

// ValidateStatus ensures the task status is a known constant.
func ValidateStatus(st TaskStatus) error {
	switch st {
	case StatusNS, StatusIP, StatusCMP, StatusBLK, StatusDEF, StatusCAN:
		return nil
	default:
		return fmt.Errorf("unknown task status %q", st)
	}
}

// ParseOptions configures how raw user task pointers are parsed and normalized.
type ParseOptions struct {
	DefaultStatus   TaskStatus
	DefaultPriority Priority
	MarkNewWork     bool
	GrammarCheck    bool
	RephraseCheck   bool
}

// ParsePointers parses raw user pointer lines and merges them with existing tasks.
// It enforces that at most one task is in IP at a time.
func ParsePointers(raw string, existing []Task, defaultStatus TaskStatus, markNewWork bool) ([]Task, error) {
	return ParsePointersWithOptions(raw, existing, ParseOptions{
		DefaultStatus:   defaultStatus,
		DefaultPriority: PriorityM,
		MarkNewWork:     markNewWork,
		GrammarCheck:    true,
		RephraseCheck:   true,
	})
}

// ParsePointersWithOptions parses raw user pointer lines using explicit normalization and priority options.
func ParsePointersWithOptions(raw string, existing []Task, opts ParseOptions) ([]Task, error) {
	if err := ValidateStatus(opts.DefaultStatus); err != nil {
		return nil, err
	}
	defPrio := opts.DefaultPriority
	if defPrio == "" {
		defPrio = PriorityM
	}
	lines := strings.Split(raw, "\n")
	tasks := make([]Task, len(existing))
	copy(tasks, existing)

	nextIDNum := len(tasks) + 1
	parsedAny := false

	for _, line := range lines {
		clean := strings.TrimSpace(line)
		if clean == "" {
			continue
		}
		lower := strings.ToLower(clean)
		if strings.HasPrefix(lower, "status") && strings.HasSuffix(lower, ":") {
			continue
		}
		clean = strings.TrimLeft(clean, "-•* \t")
		clean = strings.TrimSpace(clean)
		if clean == "" {
			continue
		}

		parsedAny = true
		explicitID := ""
		if m := taskIDPattern.FindStringSubmatch(clean); len(m) == 3 {
			explicitID = strings.ToUpper(m[1])
			clean = strings.TrimSpace(m[2])
		}

		prio := defPrio
		if m := prioTagSuffix.FindStringSubmatch(clean); len(m) == 2 {
			prio = Priority(strings.ToUpper(m[1]))
			clean = strings.TrimSpace(prioTagSuffix.ReplaceAllString(clean, ""))
		}

		st := opts.DefaultStatus
		if m := statusTagPrefix.FindStringSubmatch(clean); len(m) == 4 {
			tag := m[1]
			if tag == "" {
				tag = m[2]
			}
			st = TaskStatus(strings.ToUpper(tag))
			clean = strings.TrimSpace(m[3])
		} else if m := statusTagSuffix.FindStringSubmatch(clean); len(m) == 3 {
			tag := m[1]
			if tag == "" {
				tag = m[2]
			}
			st = TaskStatus(strings.ToUpper(tag))
			clean = strings.TrimSpace(statusTagSuffix.ReplaceAllString(clean, ""))
		}

		// Re-check priority if status tag came after priority tag.
		if m := prioTagSuffix.FindStringSubmatch(clean); len(m) == 2 {
			prio = Priority(strings.ToUpper(m[1]))
			clean = strings.TrimSpace(prioTagSuffix.ReplaceAllString(clean, ""))
		}

		if st == StatusIP {
			demoteOtherIP(tasks, explicitID)
		}

		idx := -1
		if len(existing) > 0 {
			idx = findMatchingTask(tasks, explicitID, clean)
		}
		if idx >= 0 {
			tasks[idx].Status = st
			if clean != "" {
				tasks[idx].ActualOutcome = applyTextChecks(clean, opts.GrammarCheck, opts.RephraseCheck)
			}
			continue
		}

		id := explicitID
		if id == "" {
			id = fmt.Sprintf("T%d", nextIDNum)
			nextIDNum++
		}

		desc := applyTextChecks(clean, opts.GrammarCheck, opts.RephraseCheck)
		expected := ""
		if left, right, ok := strings.Cut(clean, " – "); ok {
			desc = applyTextChecks(strings.TrimSpace(left), opts.GrammarCheck, opts.RephraseCheck)
			expected = applyTextChecks(strings.TrimSpace(right), opts.GrammarCheck, opts.RephraseCheck)
		}

		tasks = append(tasks, Task{
			ID:              id,
			Description:     desc,
			ExpectedOutcome: expected,
			ActualOutcome:   desc,
			Status:          st,
			Priority:        prio,
			IsNewWork:       opts.MarkNewWork,
		})
	}

	if !parsedAny {
		return nil, errors.New("no task pointers found in message")
	}

	EnsureSingleIP(tasks)
	return tasks, nil
}

func applyTextChecks(s string, grammarCheck, rephraseCheck bool) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	if grammarCheck {
		trimmed = NormalizeGrammar(trimmed)
	}
	if rephraseCheck {
		trimmed = RephraseTaskText(trimmed)
	}
	return trimmed
}

// NormalizeGrammar fixes common typos, acronyms, and capitalization.
func NormalizeGrammar(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	replacer := strings.NewReplacer(
		"Udpating", "Updating",
		"udpating", "updating",
		"tm1", "TM1",
		"Tm1", "TM1",
		"msl", "MSL",
		"Msl", "MSL",
		"ui", "UI",
		"brd", "BRD",
		"sap", "SAP",
		"secanrios", "scenarios",
		"listied", "listed",
		"questionaries", "questionnaires",
	)
	normalized := replacer.Replace(trimmed)
	return strings.ToUpper(normalized[:1]) + normalized[1:]
}

// RephraseTaskText converts past-tense task openings into clear action phrasing.
func RephraseTaskText(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	replacer := strings.NewReplacer(
		"updated the ", "Update the ",
		"Updated the ", "Update the ",
	)
	return replacer.Replace(trimmed)
}

// EnsureSingleIP guarantees at most one task has status IP; older IP tasks become DEF.
func EnsureSingleIP(tasks []Task) {
	lastIP := -1
	for i := range tasks {
		if tasks[i].Status == StatusIP {
			lastIP = i
		}
	}
	if lastIP == -1 {
		return
	}
	for i := range tasks {
		if i != lastIP && tasks[i].Status == StatusIP {
			tasks[i].Status = StatusDEF
		}
	}
}

// ReorderBODWithIPFirst places the IP task first as T1 and numbers the remaining tasks T2, T3, ...
func ReorderBODWithIPFirst(tasks []Task) []Task {
	if len(tasks) == 0 {
		return tasks
	}
	ipIdx := -1
	for i := range tasks {
		if tasks[i].Status == StatusIP {
			ipIdx = i
			break
		}
	}
	if ipIdx == -1 {
		ipIdx = 0
		tasks[0].Status = StatusIP
	}

	ordered := make([]Task, 0, len(tasks))
	ordered = append(ordered, tasks[ipIdx])
	for i := range tasks {
		if i != ipIdx {
			ordered = append(ordered, tasks[i])
		}
	}
	for i := range ordered {
		ordered[i].ID = fmt.Sprintf("T%d", i+1)
	}
	return ordered
}

func demoteOtherIP(tasks []Task, keepID string) {
	for i := range tasks {
		if tasks[i].Status == StatusIP && tasks[i].ID != keepID {
			tasks[i].Status = StatusDEF
		}
	}
}

func findMatchingTask(tasks []Task, id string, desc string) int {
	if id != "" {
		for i := range tasks {
			if strings.EqualFold(tasks[i].ID, id) {
				return i
			}
		}
	}
	normDesc := strings.ToLower(strings.TrimSpace(desc))
	for i := range tasks {
		if strings.ToLower(strings.TrimSpace(tasks[i].Description)) == normDesc {
			return i
		}
	}
	return -1
}

// FormatBOD formats the Beginning of Day status strictly per ALGO_Daily_Status.txt.
func FormatBOD(date time.Time, tasks []Task, cf, na, blk, availability string) (string, error) {
	if len(tasks) == 0 {
		return "", errors.New("at least one task is required for BOD")
	}
	EnsureSingleIP(tasks)

	var b strings.Builder
	fmt.Fprintf(&b, "BOD | Date: %s\n", date.Format("02-Jan-2006"))
	b.WriteString("Planned Work:\n")
	var cfTasks []string
	hasPlanned := false
	for _, t := range tasks {
		if err := ValidateStatus(t.Status); err != nil {
			return "", err
		}
		var line string
		if t.ExpectedOutcome != "" {
			line = fmt.Sprintf("[%s] – %s – %s – %s – %s", t.ID, t.Description, t.ExpectedOutcome, t.Status, t.Priority)
		} else {
			line = fmt.Sprintf("[%s] – %s – %s – %s", t.ID, t.Description, t.Status, t.Priority)
		}
		if t.Status == StatusIP {
			hasPlanned = true
			b.WriteString(line + "\n")
		} else {
			cfTasks = append(cfTasks, line)
		}
	}
	if !hasPlanned {
		b.WriteString("None\n")
	}
	b.WriteString("CF (Carry Forward):\n")
	if strings.TrimSpace(cf) != "" {
		b.WriteString(strings.TrimSpace(cf) + "\n")
	} else if len(cfTasks) > 0 {
		b.WriteString(strings.Join(cfTasks, "\n") + "\n")
	} else {
		b.WriteString("None\n")
	}
	b.WriteString("NA (New/Additional Work):\n")
	b.WriteString(nonEmptyOrNone(na) + "\n")
	b.WriteString("BLK (Blockers):\n")
	b.WriteString(nonEmptyOrNone(blk) + "\n")
	b.WriteString("Availability:\n")
	b.WriteString(nonEmptyOrNone(availability))
	return b.String(), nil
}

// FormatNOON formats the Midday Progress Update strictly per ALGO_Daily_Status.txt.
func FormatNOON(date time.Time, tasks []Task, dev, blk, rpl string) (string, error) {
	if len(tasks) == 0 {
		return "", errors.New("at least one task is required for NOON")
	}
	EnsureSingleIP(tasks)

	var b strings.Builder
	fmt.Fprintf(&b, "NOON | Date: %s\n", date.Format("02-Jan-2006"))
	b.WriteString("Against BOD:\n")
	var cfLines []string
	hasBOD := false
	for _, t := range tasks {
		if t.IsNewWork {
			continue
		}
		update := t.ActualOutcome
		if update == "" {
			update = t.Description
		}
		if t.Status == StatusNS || t.Status == StatusDEF {
			cfLines = append(cfLines, fmt.Sprintf("[%s] – %s – %s – %s", t.ID, update, t.Status, t.Priority))
			continue
		}
		hasBOD = true
		fmt.Fprintf(&b, "[%s] – %s – %s – %s\n", t.ID, update, t.Status, t.Priority)
	}
	if !hasBOD {
		b.WriteString("None\n")
	}

	if len(cfLines) > 0 {
		b.WriteString("CF (Carry Forward):\n")
		b.WriteString(strings.Join(cfLines, "\n") + "\n")
	}

	b.WriteString("NW (New Work):\n")
	hasNW := false
	for _, t := range tasks {
		if !t.IsNewWork {
			continue
		}
		hasNW = true
		update := t.ActualOutcome
		if update == "" {
			update = t.Description
		}
		fmt.Fprintf(&b, "[%s] – %s – %s\n", t.ID, t.Status, update)
	}
	if !hasNW {
		b.WriteString("None\n")
	}

	b.WriteString("DEV (Deviations):\n")
	b.WriteString(nonEmptyOrNone(dev) + "\n")
	b.WriteString("BLK (Blockers):\n")
	b.WriteString(nonEmptyOrNone(blk) + "\n")
	b.WriteString("RPL (Revised Plan):\n")
	b.WriteString(nonEmptyOrNone(rpl))
	return b.String(), nil
}

// FormatEOD formats the End of Day status strictly per ALGO_Daily_Status.txt.
func FormatEOD(date time.Time, tasks []Task, cf, blk, tomorrowFocus string) (string, error) {
	if len(tasks) == 0 {
		return "", errors.New("at least one task is required for EOD")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "EOD | Date: %s\n", date.Format("02-Jan-2006"))
	b.WriteString("Against BOD:\n")
	hasBOD := false
	for _, t := range tasks {
		if t.IsNewWork {
			continue
		}
		hasBOD = true
		outcome := t.ActualOutcome
		if outcome == "" {
			outcome = t.Description
		}
		fmt.Fprintf(&b, "[%s] – %s – %s\n", t.ID, t.Status, outcome)
	}
	if !hasBOD {
		b.WriteString("None\n")
	}

	b.WriteString("NW (New Work Completed):\n")
	hasNW := false
	for _, t := range tasks {
		if !t.IsNewWork {
			continue
		}
		hasNW = true
		outcome := t.ActualOutcome
		if outcome == "" {
			outcome = t.Description
		}
		fmt.Fprintf(&b, "[%s] – %s – %s\n", t.ID, t.Status, outcome)
	}
	if !hasNW {
		b.WriteString("None\n")
	}

	b.WriteString("CF (Carry Forward):\n")
	if strings.TrimSpace(cf) != "" {
		b.WriteString(strings.TrimSpace(cf) + "\n")
	} else {
		cfLines := carryForwardLines(tasks)
		if len(cfLines) == 0 {
			b.WriteString("None\n")
		} else {
			b.WriteString(strings.Join(cfLines, "\n") + "\n")
		}
	}

	b.WriteString("BLK (Blockers):\n")
	b.WriteString(nonEmptyOrNone(blk) + "\n")
	b.WriteString("Tomorrow's Focus:\n")
	b.WriteString(nonEmptyOrNone(tomorrowFocus))
	return b.String(), nil
}

func carryForwardLines(tasks []Task) []string {
	var lines []string
	for _, t := range tasks {
		if t.Status == StatusCMP || t.Status == StatusCAN {
			continue
		}
		lines = append(lines, fmt.Sprintf("[%s] – %s (pending; continue next working day)", t.ID, t.Description))
	}
	return lines
}

// ParseWorkingDayReply parses a user reply to the next-working-day confirmation prompt.
func ParseWorkingDayReply(text string) (isWorking bool, recognized bool) {
	clean := strings.ToLower(strings.TrimSpace(text))
	clean = strings.Trim(clean, ".!?,")
	switch clean {
	case "yes", "y", "yes it is", "working", "working day":
		return true, true
	case "no", "n", "no it is not", "holiday", "leave", "off", "not working":
		return false, true
	default:
		return false, false
	}
}

// ParseCompletionReply parses a user reply to whether a previously open IP task is completed.
func ParseCompletionReply(text string) (completed bool, recognized bool) {
	clean := strings.ToLower(strings.TrimSpace(text))
	clean = strings.Trim(clean, ".!?,")
	switch clean {
	case "yes", "y", "cmp", "completed", "done", "finished":
		return true, true
	case "no", "n", "def", "deferred", "paused", "pending", "not completed", "in progress", "ip":
		return false, true
	default:
		return false, false
	}
}

// AppendHistory appends a formatted status block to the Markdown history file.
func AppendHistory(path string, date time.Time, slot Slot, formatted string) error {
	if err := ValidateSlot(slot); err != nil {
		return err
	}
	if strings.TrimSpace(formatted) == "" {
		return errors.New("formatted status cannot be empty")
	}

	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("create history dir: %w", err)
		}
	}

	existingBytes, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read history file: %w", err)
	}
	existing := string(existingBytes)

	var entry strings.Builder
	if strings.TrimSpace(existing) == "" {
		entry.WriteString("# ALGO Daily Status History\n")
	}
	dateHeader := "## " + date.Format("02-Jan-2006")
	if !strings.Contains(existing, dateHeader) {
		entry.WriteString("\n" + dateHeader + "\n")
	}
	fmt.Fprintf(&entry, "\n### %s\n```text\n%s\n```\n", slot, strings.TrimSpace(formatted))

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("open history file: %w", err)
	}
	defer f.Close()

	if _, err := f.WriteString(entry.String()); err != nil {
		return fmt.Errorf("write history file: %w", err)
	}
	return nil
}

// NormalizeTaskText cleans up casing, common acronyms, and minor typos in task descriptions.
func NormalizeTaskText(s string) string {
	return applyTextChecks(s, true, true)
}

func nonEmptyOrNone(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "None"
	}
	return trimmed
}

// ExtractLatestCarryForward reads the most recent CF (Carry Forward) items from the history file.
func ExtractLatestCarryForward(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read history file: %w", err)
	}

	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	lastCFIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "CF (Carry Forward):" {
			lastCFIdx = i
		}
	}
	if lastCFIdx == -1 {
		return nil, nil
	}

	var items []string
	for i := lastCFIdx + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "```") ||
			strings.HasPrefix(trimmed, "NA (") ||
			strings.HasPrefix(trimmed, "BLK (") ||
			strings.HasPrefix(trimmed, "Availability:") {
			break
		}
		if strings.EqualFold(trimmed, "None") {
			return nil, nil
		}
		items = append(items, trimmed)
	}
	return items, nil
}
