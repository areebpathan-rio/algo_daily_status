package timesheet

import "strings"

// knownVerbs are base forms that may start a task line ("Fix login bug").
var knownVerbs = toSet(`implement fix test deploy create update discuss review develop prepare write build set setup
analyse analyze debug document attend support migrate configure refactor integrate investigate add remove delete
design plan research resolve handle check verify validate complete finish finalize finalise start continue coordinate
communicate demonstrate demo present train learn study explore optimize optimise improve enhance modify change correct
clean install upgrade merge release publish raise share send call meet connect sync follow assist help work draft
gather collect compile generate export import upload download monitor troubleshoot schedule organize organise conduct
perform run execute automate script convert map link extend revise rework restructure rename move close open
reply respond explain report track evaluate estimate assess audit approve submit commit push pull clone fetch mock give
take make do have get provide receive read understand think see hold keep spend lead put begin find teach go stop ship
refer apply try copy identify notify clarify simplify specify justify prepare rewrite rebuild retest redeploy fine-tune
patch host configure onboard reconcile replicate reproduce sort split store tag tune unblock wrap archive backup brief
capture correct deliver discuss fill gather iterate kick log mentor note pair polish prototype query record refine
replace reset restore scope seed shadow standardize standardise summarize summarise test triage verify walk enable disable`)

// irregularPast maps base forms to irregular past tenses.
var irregularPast = map[string]string{
	"write": "wrote", "rewrite": "rewrote", "build": "built", "rebuild": "rebuilt", "set": "set", "run": "ran",
	"make": "made", "do": "did", "have": "had", "give": "gave", "take": "took", "meet": "met", "get": "got",
	"send": "sent", "lead": "led", "put": "put", "read": "read", "begin": "began", "find": "found", "teach": "taught",
	"understand": "understood", "think": "thought", "see": "saw", "go": "went", "hold": "held", "keep": "kept",
	"spend": "spent", "split": "split", "demo": "demoed", "setup": "set up", "fine-tune": "fine-tuned",
}

// doubleFinal are verbs whose last consonant doubles before -ed/-ing.
var doubleFinal = toSet(`plan debug stop ship map submit commit refer chat set run get put drop log tag prep scrap plug sum scan admit permit occur prefer transfer`)

var pastForms = func() map[string]bool {
	m := map[string]bool{}
	for _, v := range irregularPast {
		m[strings.Fields(v)[0]] = true
	}
	return m
}()

// meetingWords start a line that reads best as "Had a meeting/call ...".
var meetingWords = toSet(`meeting meetings call calls discussion discussions session sessions sync standup huddle kt`)

func toSet(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

func firstWord(s string) (word, rest string) {
	parts := strings.SplitN(strings.TrimSpace(s), " ", 2)
	word = strings.ToLower(strings.Trim(parts[0], ",.:;"))
	if len(parts) == 2 {
		rest = parts[1]
	}
	return word, rest
}

func isPast(w string) bool {
	return pastForms[w] || (strings.HasSuffix(w, "ed") && len(w) > 4 && w != "need" && w != "speed" && w != "feed" && w != "seed")
}

// notWork are past-tense words that report a schedule change, not work done.
var notWork = toSet(`deferred postponed shifted rescheduled moved delayed blocked paused cancelled canceled awaited waited pending planned`)

// isWorkPast reports whether w is a past-tense verb that describes work done.
func isWorkPast(w string) bool { return isPast(w) && !notWork[w] }

// isVerbLike reports whether w is a known verb in base, past or -ing form.
func isVerbLike(w string) bool {
	if knownVerbs[w] || isPast(w) {
		return true
	}
	if strings.HasSuffix(w, "ing") {
		_, ok := gerundBase(w)
		return ok
	}
	return false
}

func pastOf(base string) string {
	if p, ok := irregularPast[base]; ok {
		return p
	}
	if doubleFinal[base] {
		return base + base[len(base)-1:] + "ed"
	}
	switch {
	case strings.HasSuffix(base, "e"):
		return base + "d"
	case strings.HasSuffix(base, "y") && len(base) > 1 && !strings.ContainsRune("aeiou", rune(base[len(base)-2])):
		return base[:len(base)-1] + "ied"
	}
	return base + "ed"
}

func gerundOf(base string) string {
	switch {
	case base == "setup":
		return "setting up"
	case doubleFinal[base]:
		return base + base[len(base)-1:] + "ing"
	case strings.HasSuffix(base, "ie"):
		return base[:len(base)-2] + "ying"
	case strings.HasSuffix(base, "e") && !strings.HasSuffix(base, "ee") && len(base) > 2:
		return base[:len(base)-1] + "ing"
	}
	return base + "ing"
}

// gerundBase maps "fixing" to "fix", "creating" to "create", "planning" to "plan".
func gerundBase(w string) (string, bool) {
	if !strings.HasSuffix(w, "ing") || len(w) < 5 {
		return "", false
	}
	b := w[:len(w)-3]
	if knownVerbs[b] {
		return b, true
	}
	if knownVerbs[b+"e"] {
		return b + "e", true
	}
	if n := len(b); n >= 2 && b[n-1] == b[n-2] && knownVerbs[b[:n-1]] {
		return b[:n-1], true
	}
	if strings.HasSuffix(b, "y") && knownVerbs[b[:len(b)-1]+"ie"] {
		return b[:len(b)-1] + "ie", true
	}
	return "", false
}

// toPast phrases a completed task as a past-tense activity: "Fix login bug" ->
// "Fixed login bug", "Login page" -> "Worked on Login page".
func toPast(text string) string {
	w, rest := firstWord(text)
	lower := strings.ToLower(text)
	switch {
	case w == "":
		return ""
	case strings.HasPrefix(lower, "working on ") || strings.HasPrefix(lower, "work on ") || strings.HasPrefix(lower, "worked on "):
		_, r := firstWord(rest)
		return "Worked on " + r
	case strings.HasPrefix(lower, "set up ") || strings.HasPrefix(lower, "follow up "):
		_, r := firstWord(rest)
		return capitalizeFirst(w) + " up " + r
	case isPast(w):
		return text
	case meetingWords[w]:
		return "Had " + lowerFirstWord(text)
	case knownVerbs[w]:
		return joinWords(capitalizeFirst(pastOf(w)), pastCoordinated(rest))
	case strings.HasSuffix(w, "ing"):
		if base, ok := gerundBase(w); ok {
			return joinWords(capitalizeFirst(pastOf(base)), pastCoordinated(rest))
		}
	}
	return "Worked on " + text
}

// pastCoordinated converts a second verb joined by "&" or "and": "& Review User Manual"
// -> "& reviewed User Manual".
func pastCoordinated(rest string) string {
	f := strings.SplitN(rest, " ", 3)
	if len(f) < 2 || (f[0] != "&" && !strings.EqualFold(f[0], "and")) {
		return rest
	}
	v := strings.ToLower(f[1])
	if !knownVerbs[v] {
		return rest
	}
	out := f[0] + " " + pastOf(v)
	if len(f) == 3 {
		out += " " + f[2]
	}
	return out
}

// toProgress phrases an in-progress task: "Fix login bug" -> "Worked on fixing login bug".
func toProgress(text string) string {
	w, rest := firstWord(text)
	lower := strings.ToLower(text)
	switch {
	case w == "":
		return ""
	case strings.HasPrefix(lower, "working on ") || strings.HasPrefix(lower, "work on ") || strings.HasPrefix(lower, "worked on "):
		_, r := firstWord(rest)
		return "Worked on " + r
	case isPast(w):
		return text
	case meetingWords[w]:
		return "Had " + lowerFirstWord(text)
	case knownVerbs[w]:
		return joinWords("Worked on "+gerundOf(w), rest)
	case strings.HasSuffix(w, "ing"):
		if _, ok := gerundBase(w); ok {
			return joinWords("Worked on "+w, rest)
		}
	}
	return "Worked on " + text
}

// stripLeadingVerb turns "Fixed login bug" into "login bug" and "Worked on X" into "X",
// for merging extra lines into "Also worked on ...".
func stripLeadingVerb(line string) string {
	lower := strings.ToLower(line)
	if strings.HasPrefix(lower, "worked on ") {
		return line[len("worked on "):]
	}
	w, rest := firstWord(line)
	if isVerbLike(w) && rest != "" {
		if strings.HasPrefix(strings.ToLower(rest), "up ") {
			return gerundOf(w) + " " + rest
		}
		if base, ok := baseOfPast(w); ok {
			return gerundOf(base) + " " + rest
		}
		return rest
	}
	return lowerFirstWord(line)
}

func baseOfPast(w string) (string, bool) {
	for base, p := range irregularPast {
		if p == w {
			return base, true
		}
	}
	for _, cand := range []string{strings.TrimSuffix(w, "d"), strings.TrimSuffix(w, "ed"), strings.TrimSuffix(w, "ied") + "y"} {
		if knownVerbs[cand] {
			return cand, true
		}
	}
	if strings.HasSuffix(w, "ed") && len(w) > 4 && w[len(w)-3] == w[len(w)-4] && knownVerbs[w[:len(w)-3]] {
		return w[:len(w)-3], true
	}
	return "", false
}

func joinWords(head, rest string) string {
	if strings.TrimSpace(rest) == "" {
		return head
	}
	return head + " " + rest
}
