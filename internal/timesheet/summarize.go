package timesheet

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"algo-daily-status/internal/status"
)

// MaxLinesPerDay is the most activity lines written for one day.
const MaxLinesPerDay = 5

const maxWordsPerLine = 15

type kind int

const (
	kindDone kind = iota
	kindProgress
)

type candidate struct {
	text     string
	kind     kind
	priority status.Priority
	order    int
}

var (
	idTagRe          = regexp.MustCompile(`\[\s*T\d+\s*\]\s*[–—:-]?\s*`)
	leadIDRe         = regexp.MustCompile(`^T\d+\s*[–—:-]\s*`)
	leadStatusRe     = regexp.MustCompile(`^\(?(NS|IP|CMP|BLK|DEF|CAN)\)?\s*(?:[–—:-]\s*|\s+)`)
	trailStatusRe    = regexp.MustCompile(`\s*(?:[–—-]\s*|\(\s*)(NS|IP|CMP|BLK|DEF|CAN)\s*\)?\s*$`)
	midStatusRe      = regexp.MustCompile(`\s+[–—-]\s+(NS|IP|CMP|BLK|DEF|CAN)\b`)
	trailPriorityRe  = regexp.MustCompile(`\s+[–—-]\s+[HML]\s*$`)
	pendingNoteRe    = regexp.MustCompile(`(?i)\s*\(pending; continue next working day\)`)
	noiseClauseRe    = regexp.MustCompile(`(?i)[;,.]?\s*(?:and\s+)?(?:verified\s+(?:it\s+)?on\s+staging|notified\s+(?:the\s+)?users?)\b[^;,.]*`)
	bulletRe         = regexp.MustCompile(`^\s*(?:[-*•·]+|=>|->|\d+[.)])\s*`)
	labelPrefixRe    = regexp.MustCompile(`(?i)^(?:status|update|updates|today|done|nw|new work)\s*[:\-–]\s*`)
	leadInRe         = regexp.MustCompile(`(?i)^(?:while|also|then|after that|meanwhile)\s+`)
	commitHashRe     = regexp.MustCompile(`\s*\(\s*[0-9a-f]{7,40}\s*\)`)
	planLineRe       = regexp.MustCompile(`(?i)^(?:will|i will|i'll|we will|we'll|next|tomorrow|plan to|planning to|planned to|need to|needs to|going to|to do|todo|yet to|would|shall|pending)\b`)
	clauseBreakRe    = regexp.MustCompile(`;|\s[–—-]\s|,\s*which\b|\sbecause\b|\sso that\b|\sas\s+per\b`)
	nonWordRe        = regexp.MustCompile(`[^a-z0-9#]+`)
	smallTalk        = map[string]bool{"ok": true, "okay": true, "thanks": true, "thank you": true, "done": true, "noted": true, "sure": true, "hi": true, "hello": true, "good morning": true, "none": true, "na": true, "n/a": true, "nil": true}
	statusPrefixWord = map[string]bool{"NS": true, "IP": true, "CMP": true, "BLK": true, "DEF": true, "CAN": true}
)

// Summarize turns one day's status blocks and free chat lines into at most
// MaxLinesPerDay short past-tense activity lines.
func Summarize(blocks []Block, free []Item) []string {
	var cands []candidate
	order := 0

	// Structured items: the latest slot wins for each task ID (EOD > NOON > BOD).
	type keyed struct {
		item Item
		rank int
		seq  int
	}
	latest := map[string]keyed{}
	var keys []string
	seq := 0
	for _, b := range blocks {
		for _, it := range b.Items {
			seq++
			// Without IDs ("Task title - IP - update"), the title links a task's BOD,
			// NOON and EOD lines.
			key := it.ID
			if key == "" {
				key = "title:" + dedupKey(partSplitRe.Split(it.Text, 2)[0])
			}
			r := slotRank(b.Slot)
			if cur, ok := latest[key]; !ok || r > cur.rank || (r == cur.rank && seq > cur.seq) {
				if !ok {
					keys = append(keys, key)
				}
				latest[key] = keyed{item: it, rank: r, seq: seq}
			}
		}
	}
	for _, k := range keys {
		it := latest[k].item
		st := it.Status
		if st == "" && it.Section == SectionPlanned {
			st = status.StatusIP // a plan from BOD, with no later update: work in progress
		}
		for _, c := range classify(st, it.Text) {
			c.priority = it.Priority
			c.order = order
			order++
			cands = append(cands, c)
		}
	}

	// Free chat lines.
	for _, it := range free {
		text, st, ok := cleanFreeLine(it.Text)
		if !ok {
			continue
		}
		for _, c := range classify(st, text) {
			c.order = order
			order++
			cands = append(cands, c)
		}
	}

	// Build lines, then drop duplicates and lines contained in longer ones.
	type built struct {
		candidate
		line string
		key  string
	}
	var lines []built
	for _, c := range cands {
		var line string
		if c.kind == kindProgress {
			line = toProgress(c.text)
		} else {
			line = toPast(c.text)
		}
		line = finishLine(line)
		if line == "" {
			continue
		}
		lines = append(lines, built{candidate: c, line: line, key: dedupKey(line)})
	}
	var kept []built
	for _, l := range lines {
		dup := false
		for i, k := range kept {
			if covers(k.key, l.key) {
				dup = true
				break
			}
			if covers(l.key, k.key) {
				kept[i] = l
				dup = true
				break
			}
		}
		if !dup && l.key != "" {
			kept = append(kept, l)
		}
	}

	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].kind != kept[j].kind {
			return kept[i].kind < kept[j].kind
		}
		pi, pj := priorityRank(kept[i].priority), priorityRank(kept[j].priority)
		if pi != pj {
			return pi < pj
		}
		return kept[i].order < kept[j].order
	})

	var out []string
	for i, k := range kept {
		if i < MaxLinesPerDay-1 || len(kept) == MaxLinesPerDay {
			out = append(out, k.line)
			continue
		}
		var rest []string
		for _, r := range kept[i:] {
			rest = append(rest, stripLeadingVerb(r.line))
		}
		out = append(out, "Also worked on "+joinAnd(rest))
		break
	}
	return out
}

// classify applies the Keep/Drop rules to one item's status.
func classify(st status.TaskStatus, text string) []candidate {
	text = cleanText(text)
	if text == "" || planLineRe.MatchString(text) {
		return nil
	}
	switch st {
	case status.StatusCMP, "":
		return doneLines(pickPart(text))
	case status.StatusIP:
		// "Task - IP - Reviewed the SOP; implementation in progress": what was done
		// today, then the task still in progress.
		var out []candidate
		parts := partSplitRe.Split(text, -1)
		if len(parts) > 1 {
			if d := donePart(parts[1:]); d != "" {
				out = doneLines(d)
			}
		}
		return append(out, candidate{text: parts[0], kind: kindProgress})
	case status.StatusBLK, status.StatusDEF:
		// Blocked or deferred, but the update may still say what was done today
		// ("Test Issue Goods - BLK - Reviewed SAP screens…; awaiting SOP").
		if d := donePart(partSplitRe.Split(text, -1)); d != "" {
			return doneLines(d)
		}
	}
	return nil // NS, CAN, or BLK/DEF with no work behind it
}

// donePart returns the first part that starts with a past-tense work verb, if any.
func donePart(parts []string) string {
	for _, p := range parts {
		if w, _ := firstWord(p); isWorkPast(w) {
			return p
		}
	}
	return ""
}

var doneSplitRe = regexp.MustCompile(`;\s*|,\s*and\s+`)

// doneLines splits "Reviewed X, and verified Y; awaiting Z" into one line per thing
// done ("Reviewed X", "Verified Y") and drops trailing notes that are not work.
func doneLines(text string) []candidate {
	var out []candidate
	cur := ""
	last := 0
	for _, loc := range doneSplitRe.FindAllStringIndex(text, -1) {
		next := text[loc[1]:]
		w, _ := firstWord(next)
		sep := text[loc[0]:loc[1]]
		switch {
		case isWorkPast(w):
			cur += text[last:loc[0]]
			out = append(out, candidate{text: cur, kind: kindDone})
			cur, last = "", loc[1]
		case strings.HasPrefix(sep, ";"):
			// "; awaiting SOP" or "; implementation in progress": a note, not work.
			cur += text[last:loc[0]]
			out = append(out, candidate{text: cur, kind: kindDone})
			return out
		}
	}
	cur += text[last:]
	if strings.TrimSpace(cur) != "" {
		out = append(out, candidate{text: cur, kind: kindDone})
	}
	return out
}

// cleanFreeLine strips bullets, labels and status tags from a chat line and reports
// whether it can be an activity.
func cleanFreeLine(line string) (string, status.TaskStatus, bool) {
	l := strings.TrimSpace(line)
	l = bulletRe.ReplaceAllString(l, "")
	l = labelPrefixRe.ReplaceAllString(l, "")
	l = idTagRe.ReplaceAllString(l, "")
	l = leadIDRe.ReplaceAllString(l, "")
	l = strings.TrimSpace(l)
	lower := strings.ToLower(strings.Trim(l, ".!? "))
	if l == "" || strings.HasSuffix(l, ":") || strings.HasPrefix(l, "@") || smallTalk[lower] {
		return "", "", false
	}
	if _, isYesNo := status.ParseWorkingDayReply(l); isYesNo {
		return "", "", false
	}
	var st status.TaskStatus
	if m := leadStatusRe.FindStringSubmatch(l); m != nil {
		st = status.TaskStatus(m[1])
		l = strings.TrimSpace(l[len(m[0]):])
	} else if m := trailStatusRe.FindStringSubmatch(l); m != nil {
		st = status.TaskStatus(m[1])
		l = strings.TrimSpace(l[:len(l)-len(m[0])])
	}
	if len(strings.Fields(l)) < 2 || planLineRe.MatchString(l) {
		return "", "", false
	}
	return l, st, true
}

// cleanText removes IDs, status codes, priorities and noise clauses.
func cleanText(s string) string {
	s = strings.TrimSpace(s)
	s = idTagRe.ReplaceAllString(s, "")
	s = leadIDRe.ReplaceAllString(s, "")
	s = pendingNoteRe.ReplaceAllString(s, "")
	s = midStatusRe.ReplaceAllString(s, "")
	s = trailPriorityRe.ReplaceAllString(s, "")
	if m := leadStatusRe.FindStringSubmatch(s); m != nil {
		s = s[len(m[0]):]
	}
	if m := trailStatusRe.FindStringSubmatch(s); m != nil {
		s = s[:len(s)-len(m[0])]
	}
	s = noiseClauseRe.ReplaceAllString(s, "")
	s = commitHashRe.ReplaceAllString(s, "")
	s = leadInRe.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " .;,–—-")
	if s == "" {
		return ""
	}
	return status.NormalizeTaskText(s)
}

// pickPart chooses the most useful part of "Title - outcome" text:
//   - a title that starts with a verb ("Fix Glomore delivery dates") is the activity;
//   - after a noun-phrase title ("Code Review & Improvements"), a later part that starts
//     with a past-tense verb ("Completed testing of PR #84") says what was done;
//   - otherwise the title alone ("Stock Transfer Request Process").
func pickPart(text string) string {
	parts := partSplitRe.Split(text, -1)
	if len(parts) < 2 {
		return text
	}
	if w, _ := firstWord(parts[0]); isVerbLike(w) || meetingWords[w] {
		return parts[0]
	}
	for _, p := range parts[1:] {
		if w, _ := firstWord(p); isPast(w) {
			return p
		}
	}
	return parts[0]
}

// finishLine shortens long lines at the first clause break and tidies the ends.
func finishLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(strings.Fields(s)) > maxWordsPerLine {
		if loc := clauseBreakRe.FindStringIndex(s); loc != nil && len(strings.Fields(s[:loc[0]])) >= 3 {
			s = s[:loc[0]]
		}
	}
	s = strings.Trim(s, " .;,–—-")
	return capitalizeFirst(s)
}

func slotRank(s status.Slot) int {
	switch s {
	case status.SlotEOD:
		return 3
	case status.SlotNOON:
		return 2
	case status.SlotBOD:
		return 1
	}
	return 0
}

func priorityRank(p status.Priority) int {
	switch p {
	case status.PriorityH:
		return 0
	case status.PriorityM:
		return 1
	case status.PriorityL:
		return 2
	}
	return 3
}

// dedupKey lowercases, drops punctuation and a leading verb so that "Fixed X" and
// "Fix X" compare equal.
func dedupKey(s string) string {
	words := strings.Fields(nonWordRe.ReplaceAllString(strings.ToLower(s), " "))
	if len(words) >= 2 && words[0] == "worked" && words[1] == "on" {
		words = words[2:]
	} else if len(words) > 0 && isVerbLike(words[0]) {
		words = words[1:]
	}
	if len(words) > 0 && strings.HasSuffix(words[0], "ing") && isVerbLike(words[0]) {
		words = words[1:]
	}
	return strings.Join(words, " ")
}

// covers reports whether line key a already says what b says.
func covers(a, b string) bool {
	if a == b {
		return true
	}
	return len(b) >= 8 && strings.Contains(" "+a+" ", " "+b+" ")
}

func joinAnd(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

func capitalizeFirst(s string) string {
	for i, r := range s {
		return string(unicode.ToUpper(r)) + s[i+len(string(r)):]
	}
	return s
}

func lowerFirstWord(s string) string {
	fields := strings.SplitN(s, " ", 2)
	w := fields[0]
	if w == strings.ToUpper(w) || len(w) < 2 { // acronym such as UAT or PR
		return s
	}
	for _, r := range w[1:] {
		if unicode.IsUpper(r) { // CamelCase or a product name
			return s
		}
	}
	lw := strings.ToLower(w[:1]) + w[1:]
	if len(fields) == 2 {
		return lw + " " + fields[1]
	}
	return lw
}
