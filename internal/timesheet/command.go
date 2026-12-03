package timesheet

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Action is the kind of timesheet chat command.
type Action int

const (
	// ActionFill collects, summarizes and fills a month (or previews it first).
	ActionFill Action = iota + 1
	// ActionManual sets one day's activities by hand.
	ActionManual
	// ActionStatus reports the running or last job.
	ActionStatus
	// ActionCancel drops a waiting preview or stops a running job.
	ActionCancel
	// ActionConfirm answers a waiting preview with "yes fill".
	ActionConfirm
)

// Command is a parsed timesheet chat command.
type Command struct {
	Action     Action
	Month      YearMonth
	Preview    bool
	Overwrite  []string // ISO dates whose existing HRMS text may be replaced
	Date       string   // ISO date for ActionManual
	Activities []string // ActionManual lines
	Note       string   // ActionManual: a leave/holiday marker instead of activities
}

var (
	spaceRun      = regexp.MustCompile(`\s+`)
	fillCmdRe     = regexp.MustCompile(`^(?:please\s+)?(?:preview\s+)?fill\s+(?:my\s+|the\s+)?time\s?sheets?\b(.*)$`)
	previewWordRe = regexp.MustCompile(`\bpreview\b`)
	overwriteRe   = regexp.MustCompile(`\boverwrite\b(.*)$`)
	manualCmdRe   = regexp.MustCompile(`(?is)^\s*time\s?sheet\s+([^:]+?)\s*:\s*(.+?)\s*$`)
	statusCmdRe   = regexp.MustCompile(`^time\s?sheet\s+status$`)
	cancelCmdRe   = regexp.MustCompile(`^(?:cancel\s+(?:the\s+|my\s+)?time\s?sheet(?:\s+fill)?|time\s?sheet\s+cancel)$`)
	confirmCmdRe  = regexp.MustCompile(`^yes[\s,!.]*fill(?:\s+(?:it|the\s+timesheet|timesheet|hrms))?$`)

	isoMonthRe   = regexp.MustCompile(`^(\d{4})-(\d{1,2})$`)
	slashMonthRe = regexp.MustCompile(`^(\d{1,2})[/-](\d{4})$`)
	namedMonthRe = regexp.MustCompile(`^([a-z]+)[\s,-]*(\d{4})?$`)

	dayMonNameRe = regexp.MustCompile(`^(\d{1,2})[\s/-]*([a-z]{3,})\.?(?:[\s/-]*(\d{4}))?$`)
	isoDateRe    = regexp.MustCompile(`^(\d{4})-(\d{1,2})-(\d{1,2})$`)
	dmyRe        = regexp.MustCompile(`^(\d{1,2})[/.-](\d{1,2})(?:[/.-](\d{4}))?$`)
	bareDayRe    = regexp.MustCompile(`^(\d{1,2})$`)
	dayMonJoinRe = regexp.MustCompile(`(\d{1,2})\s+([a-z]{3,})`)
)

var leaveWords = map[string]bool{
	"leave": true, "on leave": true, "holiday": true, "public holiday": true, "week off": true,
	"weekly off": true, "weekoff": true, "comp off": true, "sick leave": true, "casual leave": true,
	"absent": true, "off": true, "optional holiday": true,
}

// ParseCommand recognizes a timesheet command in a chat message. recognized is false
// for ordinary messages. A recognized command with bad arguments returns an error whose
// text can be shown to the user.
func ParseCommand(text string, now time.Time) (cmd Command, recognized bool, err error) {
	raw := strings.TrimSpace(text)
	norm := strings.ToLower(spaceRun.ReplaceAllString(raw, " "))
	norm = strings.TrimRight(norm, ".!? ")

	switch {
	case statusCmdRe.MatchString(norm):
		return Command{Action: ActionStatus}, true, nil
	case cancelCmdRe.MatchString(norm):
		return Command{Action: ActionCancel}, true, nil
	case confirmCmdRe.MatchString(norm):
		return Command{Action: ActionConfirm}, true, nil
	}

	if m := fillCmdRe.FindStringSubmatch(norm); m != nil {
		cmd := Command{Action: ActionFill, Preview: strings.HasPrefix(norm, "preview") || strings.HasPrefix(norm, "please preview")}
		rest := m[1]
		if previewWordRe.MatchString(rest) {
			cmd.Preview = true
			rest = previewWordRe.ReplaceAllString(rest, " ")
		}
		var overwritePart string
		if om := overwriteRe.FindStringSubmatchIndex(rest); om != nil {
			overwritePart = rest[om[2]:om[3]]
			rest = rest[:om[0]]
		}
		ym, err := parseMonthPhrase(rest, now)
		if err != nil {
			return Command{}, true, err
		}
		cmd.Month = ym
		if strings.TrimSpace(overwritePart) != "" {
			dates, err := parseDateList(overwritePart, ym)
			if err != nil {
				return Command{}, true, err
			}
			cmd.Overwrite = dates
		}
		return cmd, true, nil
	}

	if m := manualCmdRe.FindStringSubmatch(raw); m != nil {
		dateText := strings.ToLower(strings.TrimSpace(m[1]))
		if dateText == "status" || dateText == "cancel" {
			return Command{}, false, nil
		}
		iso, err := parseLooseDate(dateText, now)
		if err != nil {
			return Command{}, true, err
		}
		cmd := Command{Action: ActionManual, Date: iso, Month: monthOfISO(iso)}
		body := strings.TrimSpace(m[2])
		if leaveWords[strings.ToLower(strings.Trim(body, ". "))] {
			cmd.Note = strings.Trim(body, ". ")
			return cmd, true, nil
		}
		for _, part := range regexp.MustCompile(`[;\n]+`).Split(body, -1) {
			part = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(part), "-*•"))
			if part != "" {
				cmd.Activities = append(cmd.Activities, part)
			}
		}
		if len(cmd.Activities) == 0 {
			return Command{}, true, errors.New(`give the activities after the colon, for example "timesheet 10-Nov: Fixed login bug; Reviewed PR #12"`)
		}
		return cmd, true, nil
	}
	return Command{}, false, nil
}

// parseMonthPhrase resolves "", "november", "nov 2026", "2026-11", "11/2026",
// "last month" or "this month". A month name without a year means the most recent
// such month that is not in the future.
func parseMonthPhrase(phrase string, now time.Time) (YearMonth, error) {
	p := strings.TrimSpace(spaceRun.ReplaceAllString(phrase, " "))
	p = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(p, "for "), "of "))
	p = strings.TrimSpace(strings.TrimPrefix(p, "the "))
	p = strings.TrimSpace(strings.TrimSuffix(p, " month"))
	current := MonthOf(now)

	var ym YearMonth
	switch {
	case p == "" || p == "this" || p == "current" || p == "this month" || p == "current month":
		return current, nil
	case p == "last" || p == "previous" || p == "last month" || p == "previous month":
		return MonthOf(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).AddDate(0, -1, 0)), nil
	case isoMonthRe.MatchString(p):
		m := isoMonthRe.FindStringSubmatch(p)
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if mo < 1 || mo > 12 {
			return YearMonth{}, fmt.Errorf("%q is not a valid month", phrase)
		}
		ym = YearMonth{Year: y, Month: time.Month(mo)}
	case slashMonthRe.MatchString(p):
		m := slashMonthRe.FindStringSubmatch(p)
		mo, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		if mo < 1 || mo > 12 {
			return YearMonth{}, fmt.Errorf("%q is not a valid month", phrase)
		}
		ym = YearMonth{Year: y, Month: time.Month(mo)}
	case namedMonthRe.MatchString(p):
		m := namedMonthRe.FindStringSubmatch(p)
		mo, ok := monthByName(m[1])
		if !ok {
			return YearMonth{}, fmt.Errorf(`I couldn't read the month %q. Try "fill timesheet for november" or "fill timesheet 2026-11"`, strings.TrimSpace(phrase))
		}
		if m[2] != "" {
			y, _ := strconv.Atoi(m[2])
			ym = YearMonth{Year: y, Month: mo}
		} else {
			ym = YearMonth{Year: now.Year(), Month: mo}
			if ym.After(current) {
				ym.Year--
			}
		}
	default:
		return YearMonth{}, fmt.Errorf(`I couldn't read the month %q. Try "fill timesheet for november" or "fill timesheet 2026-11"`, strings.TrimSpace(phrase))
	}
	if ym.After(current) {
		return YearMonth{}, fmt.Errorf("%s is in the future, so there is nothing to fill yet", ym.Label())
	}
	return ym, nil
}

func monthByName(name string) (time.Month, bool) {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if len(name) < 3 {
		return 0, false
	}
	if name == "sept" {
		return time.September, true
	}
	for m := time.January; m <= time.December; m++ {
		full := strings.ToLower(m.String())
		if name == full || (len(name) <= len(full) && strings.HasPrefix(full, name) && len(name) == 3) {
			return m, true
		}
	}
	return 0, false
}

// parseDateList parses "07-Nov,12-Nov", "7 nov and 12 nov", "2026-11-07" or "7, 12"
// as dates inside ym.
func parseDateList(text string, ym YearMonth) ([]string, error) {
	t := dayMonJoinRe.ReplaceAllString(strings.ToLower(text), "$1-$2")
	t = strings.ReplaceAll(t, " and ", ",")
	var out []string
	seen := map[string]bool{}
	for _, tok := range regexp.MustCompile(`[,\s]+`).Split(t, -1) {
		tok = strings.TrimSpace(tok)
		if tok == "" || tok == "and" {
			continue
		}
		iso, err := parseDateInMonth(tok, ym)
		if err != nil {
			return nil, err
		}
		if !seen[iso] {
			seen[iso] = true
			out = append(out, iso)
		}
	}
	if len(out) == 0 {
		return nil, errors.New(`name the days to overwrite, for example "overwrite 07-Nov,12-Nov"`)
	}
	return out, nil
}

func parseDateInMonth(tok string, ym YearMonth) (string, error) {
	var y, mo, d int
	switch {
	case bareDayRe.MatchString(tok):
		d, _ = strconv.Atoi(tok)
		y, mo = ym.Year, int(ym.Month)
	case isoDateRe.MatchString(tok):
		m := isoDateRe.FindStringSubmatch(tok)
		y, _ = strconv.Atoi(m[1])
		mo, _ = strconv.Atoi(m[2])
		d, _ = strconv.Atoi(m[3])
	case dayMonNameRe.MatchString(tok):
		m := dayMonNameRe.FindStringSubmatch(tok)
		d, _ = strconv.Atoi(m[1])
		month, ok := monthByName(m[2])
		if !ok {
			return "", fmt.Errorf("I couldn't read the date %q", tok)
		}
		mo = int(month)
		y = ym.Year
		if m[3] != "" {
			y, _ = strconv.Atoi(m[3])
		}
	case dmyRe.MatchString(tok):
		m := dmyRe.FindStringSubmatch(tok)
		d, _ = strconv.Atoi(m[1])
		mo, _ = strconv.Atoi(m[2])
		y = ym.Year
		if m[3] != "" {
			y, _ = strconv.Atoi(m[3])
		}
	default:
		return "", fmt.Errorf("I couldn't read the date %q", tok)
	}
	iso, err := validDate(y, mo, d)
	if err != nil {
		return "", err
	}
	if !ym.Contains(iso) {
		return "", fmt.Errorf("%s is not in %s", ShortDate(iso), ym.Label())
	}
	return iso, nil
}

// parseLooseDate parses a single date such as "10-Nov", "10 nov 2026", "2026-11-10" or
// "10/11". Without a year it picks the most recent such date that is not in the future.
func parseLooseDate(text string, now time.Time) (string, error) {
	tok := dayMonJoinRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(text)), "$1-$2")
	var y, mo, d int
	hasYear := true
	switch {
	case isoDateRe.MatchString(tok):
		m := isoDateRe.FindStringSubmatch(tok)
		y, _ = strconv.Atoi(m[1])
		mo, _ = strconv.Atoi(m[2])
		d, _ = strconv.Atoi(m[3])
	case dayMonNameRe.MatchString(tok):
		m := dayMonNameRe.FindStringSubmatch(tok)
		d, _ = strconv.Atoi(m[1])
		month, ok := monthByName(m[2])
		if !ok {
			return "", fmt.Errorf(`I couldn't read the date %q. Use a date like 10-Nov`, text)
		}
		mo = int(month)
		if m[3] != "" {
			y, _ = strconv.Atoi(m[3])
		} else {
			hasYear = false
		}
	case dmyRe.MatchString(tok):
		m := dmyRe.FindStringSubmatch(tok)
		d, _ = strconv.Atoi(m[1])
		mo, _ = strconv.Atoi(m[2])
		if m[3] != "" {
			y, _ = strconv.Atoi(m[3])
		} else {
			hasYear = false
		}
	default:
		return "", fmt.Errorf(`I couldn't read the date %q. Use a date like 10-Nov`, text)
	}
	if !hasYear {
		y = now.Year()
		if iso, err := validDate(y, mo, d); err == nil && iso > now.Format("2006-01-02") {
			y--
		}
	}
	iso, err := validDate(y, mo, d)
	if err != nil {
		return "", err
	}
	if iso > now.Format("2006-01-02") {
		return "", fmt.Errorf("%s is in the future", ShortDate(iso))
	}
	return iso, nil
}

func validDate(y, mo, d int) (string, error) {
	if mo < 1 || mo > 12 || d < 1 || d > 31 {
		return "", fmt.Errorf("%02d-%02d-%04d is not a valid date", d, mo, y)
	}
	t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if t.Day() != d {
		return "", fmt.Errorf("%02d-%02d-%04d is not a valid date", d, mo, y)
	}
	return t.Format("2006-01-02"), nil
}

func monthOfISO(iso string) YearMonth {
	t, _ := time.Parse("2006-01-02", iso)
	return MonthOf(t)
}
