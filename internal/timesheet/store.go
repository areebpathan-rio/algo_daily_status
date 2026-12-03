package timesheet

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Sources of a day's activities.
const (
	SourceStatusLog = "statuslog"
	SourceHistory   = "history"
	SourceChat      = "chat"
	SourceManual    = "manual"
)

// Day is one date in activities.json. The schema matches timesheet-sync, plus the
// optional source and note fields, which hrms.mjs ignores.
type Day struct {
	Activities []string `json:"activities"`
	FilledAt   string   `json:"filledAt,omitempty"`
	Source     string   `json:"source,omitempty"`
	Note       string   `json:"note,omitempty"`
}

// Gap is a date with an HRMS row but no status.
type Gap struct {
	Date string `json:"date"`
	Note string `json:"note"`
}

// MonthFile is the content of timesheets/<YYYY>/<MM>-<Month>/activities.json.
type MonthFile struct {
	Month     string          `json:"month"`
	UpdatedAt string          `json:"updatedAt"`
	Days      map[string]*Day `json:"days"`
	Gaps      []Gap           `json:"gaps"`
}

// Generated is the summarizer's output for one day.
type Generated struct {
	Activities []string
	Source     string
}

// Store reads and writes month files under Dir.
type Store struct {
	Dir string
}

// MonthDir returns timesheets/<YYYY>/<MM>-<MonthName>.
func (s Store) MonthDir(ym YearMonth) string {
	return filepath.Join(s.Dir, fmt.Sprintf("%04d", ym.Year), fmt.Sprintf("%02d-%s", int(ym.Month), ym.Month))
}

// FilePath returns the activities.json path for ym.
func (s Store) FilePath(ym YearMonth) string {
	return filepath.Join(s.MonthDir(ym), "activities.json")
}

// Load reads the month file, or returns an empty one if it does not exist.
func (s Store) Load(ym YearMonth) (*MonthFile, error) {
	mf := &MonthFile{Month: ym.String(), Days: map[string]*Day{}}
	data, err := os.ReadFile(s.FilePath(ym))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return mf, nil
		}
		return nil, fmt.Errorf("read activities: %w", err)
	}
	if err := json.Unmarshal(data, mf); err != nil {
		return nil, fmt.Errorf("decode %s: %w", s.FilePath(ym), err)
	}
	if mf.Days == nil {
		mf.Days = map[string]*Day{}
	}
	for d, day := range mf.Days {
		if day == nil {
			delete(mf.Days, d)
		}
	}
	return mf, nil
}

// Save writes activities.json atomically and regenerates activities.md.
func (s Store) Save(ym YearMonth, mf *MonthFile, today time.Time) error {
	if err := os.MkdirAll(s.MonthDir(ym), 0755); err != nil {
		return fmt.Errorf("create month folder: %w", err)
	}
	mf.Month = ym.String()
	mf.UpdatedAt = today.Format("2006-01-02")
	if mf.Gaps == nil {
		mf.Gaps = []Gap{}
	}
	data, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return fmt.Errorf("encode activities: %w", err)
	}
	path := s.FilePath(ym)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0644); err != nil {
		return fmt.Errorf("write activities: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename activities: %w", err)
	}
	return os.WriteFile(filepath.Join(s.MonthDir(ym), "activities.md"), []byte(Render(ym, mf)), 0644)
}

// Render produces activities.md in the same layout as `hrms.mjs render`.
func Render(ym YearMonth, mf *MonthFile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Timesheet activities — %s %d\n\n", ym.Month, ym.Year)
	b.WriteString("| Date | Day | Activities | Filled in HRMS |\n|---|---|---|---|\n")
	for _, date := range mf.SortedDates() {
		day := mf.Days[date]
		t, _ := time.Parse("2006-01-02", date)
		acts := make([]string, 0, len(day.Activities))
		for _, a := range day.Activities {
			acts = append(acts, strings.ReplaceAll(a, "|", "/"))
		}
		cell := strings.Join(acts, "<br>")
		if cell == "" && day.Note != "" {
			cell = "(" + day.Note + ")"
		}
		filled := "—"
		if len(day.FilledAt) >= 10 {
			filled = day.FilledAt[:10]
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", t.Format("02/01/2006"), t.Format("Mon"), cell, filled)
	}
	if len(mf.Gaps) > 0 {
		b.WriteString("\n## Days with no status message\n\n")
		for _, g := range mf.Gaps {
			t, _ := time.Parse("2006-01-02", g.Date)
			fmt.Fprintf(&b, "- %s — %s\n", t.Format("02/01/2006"), g.Note)
		}
	}
	return b.String()
}

// SortedDates returns the dates of the month file in order.
func (mf *MonthFile) SortedDates() []string {
	dates := make([]string, 0, len(mf.Days))
	for d := range mf.Days {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	return dates
}

// Merge applies generated activities with the timesheet-sync merge rules:
//   - a manual day is never replaced;
//   - a day not yet filled is replaced;
//   - a filled day is kept, unless its date is in overwrite (then it is regenerated
//     and its filledAt cleared so it is filled again).
//
// It returns the dates whose activities changed.
func (mf *MonthFile) Merge(gen map[string]Generated, overwrite map[string]bool) []string {
	var changed []string
	dates := make([]string, 0, len(gen))
	for d := range gen {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	for _, d := range dates {
		g := gen[d]
		if len(g.Activities) == 0 {
			continue
		}
		cur := mf.Days[d]
		switch {
		case cur == nil:
			mf.Days[d] = &Day{Activities: g.Activities, Source: g.Source}
			changed = append(changed, d)
		case cur.Source == SourceManual:
			// keep the user's own lines
		case cur.FilledAt == "" || overwrite[d]:
			if !equalLines(cur.Activities, g.Activities) {
				changed = append(changed, d)
			}
			cur.Activities = g.Activities
			cur.Source = g.Source
			cur.Note = ""
			if overwrite[d] {
				cur.FilledAt = ""
			}
		}
		mf.removeGap(d)
	}
	return changed
}

// SetManual stores the user's own lines (or a leave note) for a date.
func (mf *MonthFile) SetManual(date string, activities []string, note string) (wasFilled bool) {
	cur := mf.Days[date]
	wasFilled = cur != nil && cur.FilledAt != ""
	mf.Days[date] = &Day{Activities: activities, Source: SourceManual, Note: note}
	if activities == nil {
		mf.Days[date].Activities = []string{}
	}
	mf.removeGap(date)
	return wasFilled
}

func (mf *MonthFile) removeGap(date string) {
	out := mf.Gaps[:0]
	for _, g := range mf.Gaps {
		if g.Date != date {
			out = append(out, g)
		}
	}
	mf.Gaps = out
}

// SetGaps records HRMS rows that have no activities, skipping days the file already covers.
func (mf *MonthFile) SetGaps(dates []string) {
	mf.Gaps = []Gap{}
	seen := map[string]bool{}
	sort.Strings(dates)
	for _, d := range dates {
		if seen[d] {
			continue
		}
		seen[d] = true
		if day := mf.Days[d]; day != nil && (len(day.Activities) > 0 || day.Note != "") {
			continue
		}
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			continue
		}
		mf.Gaps = append(mf.Gaps, Gap{Date: d, Note: t.Format("Monday") + " - no status"})
	}
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
