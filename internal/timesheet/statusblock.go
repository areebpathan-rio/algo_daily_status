package timesheet

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"algo-daily-status/internal/status"
)

// Section is the part of a status block an item came from.
type Section string

const (
	SectionPlanned Section = "planned" // BOD "Planned Work"
	SectionAgainst Section = "against" // NOON/EOD "Against BOD"
	SectionNew     Section = "new"     // NOON "NW (New Work)" / EOD "NW (New Work Completed)"
	SectionFree    Section = "free"    // a free-text chat line
)

// Item is one task line of a day, from a formatted status, the status log or a chat line.
type Item struct {
	Slot     status.Slot
	Section  Section
	ID       string
	Status   status.TaskStatus
	Priority status.Priority
	Text     string
}

// Block is one parsed BOD/NOON/EOD status for a date (YYYY-MM-DD).
type Block struct {
	Date  string
	Slot  status.Slot
	Items []Item
}

var (
	blockHeaderRe = regexp.MustCompile(`(?i)^(BOD|NOON|EOD)\s*\|\s*Date\s*:\s*(\S+)`)
	taskIDRe      = regexp.MustCompile(`^\[?\s*(T\d+)\s*\]?\s*(?:[–—:-]\s*)?(.*)$`)
	partSplitRe   = regexp.MustCompile(`\s+[–—-]\s+`)
	fenceStartRe  = regexp.MustCompile("^```")
)

// ParseStatusBlock parses a formatted status such as
//
//	EOD | Date: 07-Nov-2026
//	Against BOD:
//	[T1] – CMP – Fixed PO-to-SO delivery dates
//
// It reports false when text is not a formatted status.
func ParseStatusBlock(text string) (Block, bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) {
		return Block{}, false
	}
	m := blockHeaderRe.FindStringSubmatch(strings.TrimSpace(lines[i]))
	if m == nil {
		return Block{}, false
	}
	date, err := parseBlockDate(m[2])
	if err != nil {
		return Block{}, false
	}
	b := Block{Date: date, Slot: status.Slot(strings.ToUpper(m[1]))}

	section := Section("")
	for _, line := range lines[i+1:] {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		if sec, isHeader := sectionOf(l); isHeader {
			section = sec
			continue
		}
		if section != SectionPlanned && section != SectionAgainst && section != SectionNew {
			continue
		}
		upper := strings.ToUpper(l)
		if upper == "NONE" || strings.HasPrefix(upper, "NO TASK ASSIGNED") {
			continue
		}
		if it, ok := parseTaskLine(l, b.Slot, section); ok {
			b.Items = append(b.Items, it)
		}
	}
	return b, true
}

func parseBlockDate(s string) (string, error) {
	s = strings.TrimRight(strings.TrimSpace(s), ".,")
	if len(s) >= 6 && strings.Count(s, "-") == 2 {
		parts := strings.Split(s, "-")
		if len(parts[1]) == 3 {
			parts[1] = strings.ToUpper(parts[1][:1]) + strings.ToLower(parts[1][1:])
			if t, err := time.Parse("2-Jan-2006", strings.Join(parts, "-")); err == nil {
				return t.Format("2006-01-02"), nil
			}
		}
	}
	for _, layout := range []string{"02-01-2006", "2-1-2006", "02/01/2006", "2/1/2006", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("unrecognized date %q", s)
}

// sectionOf recognizes a section header line. Unknown headers (BLK, DEV, RPL, CF,
// NA, Availability, Tomorrow's Focus) map to "" so their lines are ignored.
func sectionOf(line string) (Section, bool) {
	l := strings.ToLower(strings.TrimSpace(line))
	if !strings.HasSuffix(l, ":") {
		return "", false
	}
	switch {
	case strings.HasPrefix(l, "planned work"):
		return SectionPlanned, true
	case strings.HasPrefix(l, "against bod"):
		return SectionAgainst, true
	case strings.HasPrefix(l, "nw (") || strings.HasPrefix(l, "new work"):
		return SectionNew, true
	case strings.HasPrefix(l, "cf (") || strings.HasPrefix(l, "carry forward"),
		strings.HasPrefix(l, "na (") || strings.HasPrefix(l, "blk (") || strings.HasPrefix(l, "blockers"),
		strings.HasPrefix(l, "dev (") || strings.HasPrefix(l, "rpl (") || strings.HasPrefix(l, "availability"),
		strings.HasPrefix(l, "tomorrow"):
		return "", true
	}
	return "", false
}

// parseTaskLine reads "[T1] – text – IP – H", "[T1] – CMP – outcome" and similar.
// A part that is exactly a status code is the status; H/M/L is the priority; the
// remaining parts are the text.
func parseTaskLine(line string, slot status.Slot, section Section) (Item, bool) {
	it := Item{Slot: slot, Section: section}
	rest := line
	if m := taskIDRe.FindStringSubmatch(line); m != nil && strings.HasPrefix(strings.TrimLeft(line, "[ "), "T") {
		it.ID = strings.ToUpper(m[1])
		rest = m[2]
	}
	var texts []string
	for _, p := range partSplitRe.Split(strings.TrimSpace(rest), -1) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		up := strings.ToUpper(p)
		if status.ValidateStatus(status.TaskStatus(up)) == nil && it.Status == "" {
			it.Status = status.TaskStatus(up)
			continue
		}
		if (up == "H" || up == "M" || up == "L") && it.Priority == "" {
			it.Priority = status.Priority(up)
			continue
		}
		texts = append(texts, p)
	}
	if len(texts) == 0 {
		return Item{}, false
	}
	if slot == status.SlotBOD {
		it.Text = texts[0] // description; the rest is the expected outcome
	} else {
		it.Text = strings.Join(texts, " – ")
	}
	return it, true
}

// ParseHistoryFile reads every fenced status block in the Markdown history file.
// A missing file returns no blocks and no error.
func ParseHistoryFile(path string) ([]Block, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read history file: %w", err)
	}
	var blocks []Block
	var cur []string
	inFence := false
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if fenceStartRe.MatchString(strings.TrimSpace(line)) {
			if inFence {
				if b, ok := ParseStatusBlock(strings.Join(cur, "\n")); ok {
					blocks = append(blocks, b)
				}
				cur = nil
			}
			inFence = !inFence
			continue
		}
		if inFence {
			cur = append(cur, line)
		}
	}
	return blocks, nil
}

// BlockFromLog converts a status log record into a Block.
func BlockFromLog(rec status.LogRecord) Block {
	b := Block{Date: rec.Date, Slot: rec.Slot}
	for _, t := range rec.Tasks {
		it := Item{Slot: rec.Slot, ID: t.ID, Status: t.Status, Priority: t.Priority}
		switch {
		case rec.Slot == status.SlotBOD:
			it.Section = SectionPlanned
			it.Text = t.Description
		case t.IsNewWork:
			it.Section = SectionNew
		default:
			it.Section = SectionAgainst
		}
		if rec.Slot != status.SlotBOD {
			it.Text = t.ActualOutcome
			if strings.TrimSpace(it.Text) == "" {
				it.Text = t.Description
			}
		}
		if strings.TrimSpace(it.Text) != "" {
			b.Items = append(b.Items, it)
		}
	}
	return b
}

// FreeTextItems turns a free-form chat message into one item per non-empty line.
func FreeTextItems(text string) []Item {
	var out []Item
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if l := strings.TrimSpace(line); l != "" {
			out = append(out, Item{Section: SectionFree, Text: l})
		}
	}
	return out
}
