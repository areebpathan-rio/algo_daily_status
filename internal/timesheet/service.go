package timesheet

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MessagePrefix starts every agent reply about the timesheet (TS-12).
const MessagePrefix = "Timesheet |"

// maxMessageChars keeps each chat reply well under Google Chat's message size limit.
const maxMessageChars = 3500

// HRMS fill result codes, the same as timesheet-sync's hrms.mjs.
const (
	StatusFilled       = "FILLED"
	StatusAlready      = "ALREADY"
	StatusHasOtherText = "HAS_OTHER_TEXT"
	StatusNoRow        = "NO_ROW"
	StatusLocked       = "LOCKED"
	StatusNotSaved     = "NOT_SAVED"
	StatusWouldFill    = "WOULD_FILL"
)

// FillEntry is one day to type into HRMS.
type FillEntry struct {
	Date string // YYYY-MM-DD
	Text string
}

// FillOptions controls a fill.
type FillOptions struct {
	DryRun    bool
	Overwrite map[string]bool
}

// DayResult is the outcome for one date.
type DayResult struct {
	Date     string
	Status   string
	Existing string
}

// FillReport is what the HRMS driver returns.
type FillReport struct {
	Results []DayResult
	// EmptyRows are dates that have an HRMS row with an empty Activities box and are not
	// among the known dates.
	EmptyRows []string
}

// Filler types activities into the HRMS timesheet.
type Filler interface {
	Fill(ctx context.Context, ym YearMonth, entries []FillEntry, known []string, opts FillOptions, notify func(string)) (FillReport, error)
}

// Request asks the service to process a month.
type Request struct {
	Month     YearMonth
	Preview   bool     // stop after saving and ask for a Yes
	Confirmed bool     // a Yes to an earlier preview: fill the saved lines without collecting again
	Overwrite []string // dates whose existing HRMS text may be replaced
	SenderID  string   // Google Chat user whose messages count
	DryRun    bool     // report what would be filled without typing (CLI)
	Dates     []string // only fill these dates (CLI)
}

// Outcome is what the service reports back.
type Outcome struct {
	Messages        []string
	AwaitingConfirm bool   // a preview is waiting for Yes/No
	Summary         string // one line for "timesheet status"
}

// Service runs timesheet jobs.
type Service struct {
	Collector *Collector
	Store     Store
	Filler    Filler // nil disables HRMS filling
	Loc       *time.Location
	Now       func() time.Time
	// Joiner separates activity lines inside the HRMS box (timesheet-sync uses "\n").
	Joiner string
}

func (s *Service) now() time.Time {
	t := time.Now()
	if s.Now != nil {
		t = s.Now()
	}
	if s.Loc != nil {
		t = t.In(s.Loc)
	}
	return t
}

func (s *Service) joiner() string {
	if s.Joiner == "" {
		return "\n"
	}
	return s.Joiner
}

// Run processes one request. notify posts progress messages while it runs.
func (s *Service) Run(ctx context.Context, req Request, notify func(string)) Outcome {
	if notify == nil {
		notify = func(string) {}
	}
	ym := req.Month
	overwrite := toSet2(req.Overwrite)
	mf, err := s.Store.Load(ym)
	if err != nil {
		return failure(ym, err)
	}

	var notes, warnings []string
	if !req.Confirmed {
		col, err := s.Collector.Collect(ctx, ym, req.SenderID)
		if err != nil {
			return failure(ym, err)
		}
		notes, warnings = col.Notes, col.Warnings
		gen := map[string]Generated{}
		for _, d := range col.SortedDates() {
			day := col.Days[d]
			gen[d] = Generated{Activities: Summarize(day.Blocks, day.Free), Source: day.Source}
		}
		mf.Merge(gen, overwrite)
		if err := s.Store.Save(ym, mf, s.now()); err != nil {
			return failure(ym, err)
		}
	}

	if len(mf.Days) == 0 {
		msg := fmt.Sprintf("%s %s\nI found no statuses for %s in this Space, so there is nothing to fill.", MessagePrefix, ym.Label(), ym.Label())
		if len(warnings) > 0 {
			msg += "\nCould not read: " + strings.Join(warnings, "; ")
		}
		return Outcome{Messages: []string{msg}, Summary: fmt.Sprintf("%s: no statuses found", ym.Label())}
	}

	lines := s.activityLines(mf, ym)
	if req.Preview {
		msgs := splitMessage(fmt.Sprintf("%s %s – preview\n%s", MessagePrefix, ym.Label(), strings.Join(lines, "\n")),
			fmt.Sprintf("%s %s – preview (continued)", MessagePrefix, ym.Label()))
		tail := ""
		if len(notes) > 0 {
			tail += "Note: " + strings.Join(notes, "; ") + "\n"
		}
		if len(warnings) > 0 {
			tail += "Could not read: " + strings.Join(warnings, "; ") + "\n"
		}
		tail += fmt.Sprintf("Reply Yes to fill HRMS with these lines, or No to cancel. To change a day first: \"timesheet %s: <activities>\".", ShortDate(mf.SortedDates()[0]))
		msgs = append(msgs, fmt.Sprintf("%s %s\n%s", MessagePrefix, ym.Label(), tail))
		return Outcome{Messages: msgs, AwaitingConfirm: true, Summary: fmt.Sprintf("%s: preview of %d days waiting for your Yes", ym.Label(), len(lines))}
	}

	if s.Filler == nil {
		return Outcome{Messages: []string{fmt.Sprintf("%s %s\nHRMS filling is turned off in the agent settings. The activities are saved in %s.", MessagePrefix, ym.Label(), s.Store.FilePath(ym))}}
	}

	only := toSet2(req.Dates)
	var entries []FillEntry
	for _, d := range mf.SortedDates() {
		day := mf.Days[d]
		if len(day.Activities) == 0 || (len(only) > 0 && !only[d]) {
			continue
		}
		if day.FilledAt != "" && !overwrite[d] {
			continue
		}
		entries = append(entries, FillEntry{Date: d, Text: strings.Join(day.Activities, s.joiner())})
	}
	if len(entries) == 0 {
		msg := fmt.Sprintf("%s %s\nAll %d days with activities are already filled in HRMS. Nothing to do.", MessagePrefix, ym.Label(), len(lines))
		return Outcome{Messages: []string{msg}, Summary: fmt.Sprintf("%s: already filled", ym.Label())}
	}

	var msgs []string
	if !req.Confirmed {
		msgs = append(msgs, splitMessage(fmt.Sprintf("%s %s – activities\n%s", MessagePrefix, ym.Label(), strings.Join(lines, "\n")),
			fmt.Sprintf("%s %s – activities (continued)", MessagePrefix, ym.Label()))...)
	}
	verb := "Filling"
	if req.DryRun {
		verb = "Checking (dry run)"
	}
	notify(fmt.Sprintf("%s %s\n%s %d day(s) in HRMS. A Chrome window will open on your PC.", MessagePrefix, ym.Label(), verb, len(entries)))

	report, err := s.Filler.Fill(ctx, ym, entries, mf.SortedDates(), FillOptions{DryRun: req.DryRun, Overwrite: overwrite}, notify)
	if err != nil {
		msg := fmt.Sprintf("%s %s\nHRMS fill stopped: %s\nThe activities are saved in %s. Send the command again to retry; days already filled are skipped.", MessagePrefix, ym.Label(), err, s.Store.FilePath(ym))
		if errors.Is(err, context.Canceled) {
			msg = fmt.Sprintf("%s %s\nThe fill was stopped. Days filled before it stopped are kept; send the command again to finish.", MessagePrefix, ym.Label())
		}
		// Keep whatever was confirmed before the failure.
		s.applyReport(mf, report, req.DryRun)
		_ = s.Store.Save(ym, mf, s.now())
		return Outcome{Messages: append(msgs, msg), Summary: fmt.Sprintf("%s: fill failed (%s)", ym.Label(), err)}
	}
	s.applyReport(mf, report, req.DryRun)
	if !req.DryRun {
		mf.SetGaps(report.EmptyRows)
	}
	if err := s.Store.Save(ym, mf, s.now()); err != nil {
		return Outcome{Messages: append(msgs, fmt.Sprintf("%s %s\nFilled HRMS, but could not save activities.json: %s", MessagePrefix, ym.Label(), err))}
	}
	result, summary := s.resultMessage(ym, mf, report, notes, warnings, req.DryRun)
	return Outcome{Messages: append(msgs, splitMessage(result, MessagePrefix+" "+ym.Label()+" – result (continued)")...), Summary: summary}
}

// applyReport stamps filledAt on days that HRMS confirmed after a reload.
func (s *Service) applyReport(mf *MonthFile, report FillReport, dryRun bool) {
	if dryRun {
		return
	}
	stamp := s.now().UTC().Format(time.RFC3339)
	for _, r := range report.Results {
		if day := mf.Days[r.Date]; day != nil && (r.Status == StatusFilled || r.Status == StatusAlready) {
			day.FilledAt = stamp
		}
	}
}

func (s *Service) activityLines(mf *MonthFile, ym YearMonth) []string {
	var lines []string
	for _, d := range mf.SortedDates() {
		day := mf.Days[d]
		var text string
		switch {
		case len(day.Activities) > 0:
			text = strings.Join(day.Activities, "; ")
		case day.Note != "":
			text = "(" + day.Note + ")"
		default:
			continue
		}
		suffix := ""
		if day.FilledAt != "" {
			suffix = " [already filled]"
		} else if day.Source == SourceManual {
			suffix = " [your text]"
		}
		lines = append(lines, fmt.Sprintf("%s: %s%s", dayLabel(d), text, suffix))
	}
	return lines
}

func (s *Service) resultMessage(ym YearMonth, mf *MonthFile, report FillReport, notes, warnings []string, dryRun bool) (string, string) {
	counts := map[string]int{}
	byStatus := map[string][]DayResult{}
	for _, r := range report.Results {
		counts[r.Status]++
		byStatus[r.Status] = append(byStatus[r.Status], r)
	}
	var b strings.Builder
	title := "done"
	if dryRun {
		title = "dry run (nothing was typed)"
	}
	fmt.Fprintf(&b, "%s %s – %s\n", MessagePrefix, ym.Label(), title)
	if dryRun {
		fmt.Fprintf(&b, "Would fill %d · Already there %d · Has other text %d · No HRMS row %d · Locked %d\n",
			counts[StatusWouldFill], counts[StatusAlready], counts[StatusHasOtherText], counts[StatusNoRow], counts[StatusLocked])
	} else {
		fmt.Fprintf(&b, "Filled %d · Already there %d · Kept existing text %d · No HRMS row %d · Locked %d · Not saved %d\n",
			counts[StatusFilled], counts[StatusAlready], counts[StatusHasOtherText], counts[StatusNoRow], counts[StatusLocked], counts[StatusNotSaved])
	}
	if rs := byStatus[StatusHasOtherText]; len(rs) > 0 {
		b.WriteString("These days already had different text in HRMS, so I left them:\n")
		var ds []string
		for _, r := range rs {
			fmt.Fprintf(&b, "%s: %s\n", ShortDate(r.Date), strings.ReplaceAll(r.Existing, "\n", " / "))
			ds = append(ds, ShortDate(r.Date))
		}
		fmt.Fprintf(&b, "To replace them: \"fill timesheet for %s overwrite %s\"\n", strings.ToLower(ym.Month.String()), strings.Join(ds, ","))
	}
	if rs := byStatus[StatusNoRow]; len(rs) > 0 {
		fmt.Fprintf(&b, "No HRMS row (no attendance or week off): %s\n", joinDates(rs))
	}
	if rs := byStatus[StatusLocked]; len(rs) > 0 {
		fmt.Fprintf(&b, "Locked in HRMS (read-only): %s\n", joinDates(rs))
	}
	if rs := byStatus[StatusNotSaved]; len(rs) > 0 {
		fmt.Fprintf(&b, "HRMS did not keep the text for: %s. Send the command again to retry those days.\n", joinDates(rs))
	}
	if !dryRun && len(mf.Gaps) > 0 {
		var gs []string
		for _, g := range mf.Gaps {
			gs = append(gs, ShortDate(g.Date))
		}
		fmt.Fprintf(&b, "Days in HRMS with no status: %s. Reply \"timesheet %s: <activities>\" or \"timesheet %s: Leave\".\n", strings.Join(gs, ", "), gs[0], gs[0])
	}
	if len(notes) > 0 {
		fmt.Fprintf(&b, "Note: %s\n", strings.Join(notes, "; "))
	}
	if len(warnings) > 0 {
		fmt.Fprintf(&b, "Could not read: %s\n", strings.Join(warnings, "; "))
	}
	if !dryRun {
		b.WriteString("Submitting the timesheet for approval in HRMS is left to you.")
	}
	summary := fmt.Sprintf("%s: filled %d, already %d, kept existing %d, no row %d, not saved %d, gaps %d",
		ym.Label(), counts[StatusFilled], counts[StatusAlready], counts[StatusHasOtherText], counts[StatusNoRow], counts[StatusNotSaved], len(mf.Gaps))
	return strings.TrimRight(b.String(), "\n"), summary
}

// SetManual stores the user's own activities (or a leave note) for one date.
func (s *Service) SetManual(date string, activities []string, note string) (string, error) {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return "", err
	}
	ym := MonthOf(t)
	mf, err := s.Store.Load(ym)
	if err != nil {
		return "", err
	}
	wasFilled := mf.SetManual(date, activities, note)
	if err := s.Store.Save(ym, mf, s.now()); err != nil {
		return "", err
	}
	month := strings.ToLower(ym.Month.String())
	if note != "" {
		return fmt.Sprintf("%s Saved %s as %s. It won't be listed as a day without a status.", MessagePrefix, t.Format("02-Jan-2006"), note), nil
	}
	msg := fmt.Sprintf("%s Saved %s: %s\nSend \"fill timesheet for %s\" to put it in HRMS.", MessagePrefix, t.Format("02-Jan-2006"), strings.Join(activities, "; "), month)
	if wasFilled {
		msg = fmt.Sprintf("%s Saved %s: %s\nThat day is already filled in HRMS, so send \"fill timesheet for %s overwrite %s\" to replace it.", MessagePrefix, t.Format("02-Jan-2006"), strings.Join(activities, "; "), month, t.Format("02-Jan"))
	}
	return msg, nil
}

func failure(ym YearMonth, err error) Outcome {
	return Outcome{
		Messages: []string{fmt.Sprintf("%s %s\nSomething went wrong: %s", MessagePrefix, ym.Label(), err)},
		Summary:  fmt.Sprintf("%s: failed (%s)", ym.Label(), err),
	}
}

func joinDates(rs []DayResult) string {
	ds := make([]string, 0, len(rs))
	for _, r := range rs {
		ds = append(ds, ShortDate(r.Date))
	}
	return strings.Join(ds, ", ")
}

func toSet2(items []string) map[string]bool {
	m := map[string]bool{}
	for _, it := range items {
		m[it] = true
	}
	return m
}

// splitMessage breaks a long message into chunks at line boundaries. Later chunks get
// the continuation header.
func splitMessage(text, contHeader string) []string {
	if len(text) <= maxMessageChars {
		return []string{text}
	}
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(text, "\n") {
		if cur.Len() > 0 && cur.Len()+len(line)+1 > maxMessageChars {
			out = append(out, strings.TrimRight(cur.String(), "\n"))
			cur.Reset()
			cur.WriteString(contHeader + "\n")
		}
		cur.WriteString(line + "\n")
	}
	if cur.Len() > 0 {
		out = append(out, strings.TrimRight(cur.String(), "\n"))
	}
	return out
}
