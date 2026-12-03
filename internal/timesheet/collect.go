package timesheet

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"algo-daily-status/internal/chat"
	"algo-daily-status/internal/status"
)

// MessageSource lists a Space's messages in a time range.
type MessageSource interface {
	ListMessagesRange(ctx context.Context, spaceID string, from, to time.Time) ([]chat.Message, error)
}

// Collector gathers one month of statuses from the status log, the history file and
// the agent's Google Chat Space, in that priority order per day.
type Collector struct {
	StatusLogDir string
	HistoryFile  string
	Chat         MessageSource // optional
	SpaceID      string
	Loc          *time.Location
	// IsAgentText reports messages written by the agent (reminders, replies), which are
	// never used as activities.
	IsAgentText func(text string) bool
}

// DayData is everything known about one date, from a single source.
type DayData struct {
	Source string
	Blocks []Block
	Free   []Item
}

// Collected is the result of Collect.
type Collected struct {
	Days     map[string]*DayData
	Notes    []string // date assumptions worth telling the user
	Warnings []string // sources that could not be read
}

// Collect gathers statuses for ym. senderID is the Google Chat user (users/...) whose
// messages count; empty means every human message in the Space.
func (c *Collector) Collect(ctx context.Context, ym YearMonth, senderID string) (Collected, error) {
	res := Collected{Days: map[string]*DayData{}}

	// 1. Structured status log written by the agent.
	recs, err := status.ReadStatusLog(c.StatusLogDir, ym.Year, ym.Month)
	if err != nil {
		res.Warnings = append(res.Warnings, "status log: "+err.Error())
	}
	for _, rec := range recs {
		if !ym.Contains(rec.Date) {
			continue
		}
		res.add(rec.Date, SourceStatusLog, BlockFromLog(rec))
	}

	// 2. Markdown history.
	blocks, err := ParseHistoryFile(c.HistoryFile)
	if err != nil {
		res.Warnings = append(res.Warnings, "history: "+err.Error())
	}
	for _, b := range blocks {
		if ym.Contains(b.Date) && !res.hasOther(b.Date, SourceHistory) {
			res.add(b.Date, SourceHistory, b)
		}
	}

	// 3. Google Chat, for dates still missing.
	if c.Chat != nil && c.SpaceID != "" {
		if err := c.collectChat(ctx, ym, senderID, &res); err != nil {
			res.Warnings = append(res.Warnings, "Google Chat: "+err.Error())
		}
	}
	return res, nil
}

func (c *Collector) collectChat(ctx context.Context, ym YearMonth, senderID string, res *Collected) error {
	loc := c.Loc
	if loc == nil {
		loc = time.Local
	}
	// Statuses posted just after midnight on the 1st of next month can still belong to
	// the last day of ym, so read one extra day.
	msgs, err := c.Chat.ListMessagesRange(ctx, c.SpaceID, ym.Start(loc), ym.End(loc).Add(24*time.Hour))
	if err != nil {
		return err
	}
	chatBlocks := map[string][]Block{}
	chatFree := map[string][]Item{}
	for _, m := range msgs {
		isBot := strings.EqualFold(m.SenderType, "BOT")
		fromUser := !isBot && (senderID == "" || m.SenderName == senderID)
		created := m.CreateTime.In(loc).Format("2006-01-02")

		if b, ok := ParseStatusBlock(m.Text); ok {
			if !fromUser && !isBot {
				continue
			}
			if !ym.Contains(b.Date) {
				continue
			}
			if b.Date != created {
				res.Notes = append(res.Notes, fmt.Sprintf("a %s status dated %s was posted on %s; I used %s", b.Slot, ShortDate(b.Date), ShortDate(created), ShortDate(b.Date)))
			}
			chatBlocks[b.Date] = append(chatBlocks[b.Date], b)
			continue
		}
		if !fromUser || !ym.Contains(created) {
			continue
		}
		text := strings.TrimSpace(m.Text)
		if text == "" || (c.IsAgentText != nil && c.IsAgentText(text)) {
			continue
		}
		if _, isCmd, _ := ParseCommand(text, m.CreateTime.In(loc)); isCmd {
			continue
		}
		chatFree[created] = append(chatFree[created], FreeTextItems(text)...)
	}

	dates := map[string]bool{}
	for d := range chatBlocks {
		dates[d] = true
	}
	for d := range chatFree {
		dates[d] = true
	}
	for d := range dates {
		if res.Days[d] != nil {
			continue // a better source already covers this day
		}
		// Raw pointers typed to the agent are only used when no formatted status exists.
		day := &DayData{Source: SourceChat, Blocks: chatBlocks[d]}
		if len(day.Blocks) == 0 {
			day.Free = chatFree[d]
		}
		res.Days[d] = day
	}
	return nil
}

func (r *Collected) add(date, source string, b Block) {
	day := r.Days[date]
	if day == nil {
		day = &DayData{Source: source}
		r.Days[date] = day
	}
	if day.Source != source {
		return
	}
	day.Blocks = append(day.Blocks, b)
}

func (r *Collected) hasOther(date, source string) bool {
	day := r.Days[date]
	return day != nil && day.Source != source
}

// SortedDates returns the collected dates in order.
func (r Collected) SortedDates() []string {
	out := make([]string, 0, len(r.Days))
	for d := range r.Days {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}
