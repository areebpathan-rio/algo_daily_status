package status

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LogRecord is one finalized BOD/NOON/EOD status, stored as a JSON line in
// <dir>/YYYY-MM.jsonl. It keeps the exact task statuses, so the timesheet
// summarizer does not have to parse formatted text.
type LogRecord struct {
	Date     string    `json:"date"` // YYYY-MM-DD in the agent's time zone
	Slot     Slot      `json:"slot"`
	PostedAt time.Time `json:"posted_at"`
	Tasks    []Task    `json:"tasks"`
}

// StatusLogFile returns the JSONL file that holds records for the month of date.
func StatusLogFile(dir string, date time.Time) string {
	return filepath.Join(dir, date.Format("2006-01")+".jsonl")
}

// AppendStatusLog appends one record for a finalized status. An empty dir disables the log.
func AppendStatusLog(dir string, date time.Time, slot Slot, tasks []Task) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	if err := ValidateSlot(slot); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create status log dir: %w", err)
	}
	rec := LogRecord{
		Date:     date.Format("2006-01-02"),
		Slot:     slot,
		PostedAt: date,
		Tasks:    append([]Task(nil), tasks...),
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode status log record: %w", err)
	}
	f, err := os.OpenFile(StatusLogFile(dir, date), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("open status log: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write status log: %w", err)
	}
	return nil
}

// ReadStatusLog returns all records of the month file for year/month. A missing file
// returns no records and no error. Lines that do not parse are skipped.
func ReadStatusLog(dir string, year int, month time.Month) ([]LogRecord, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil
	}
	path := filepath.Join(dir, fmt.Sprintf("%04d-%02d.jsonl", year, int(month)))
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open status log: %w", err)
	}
	defer f.Close()

	var out []LogRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec LogRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read status log: %w", err)
	}
	return out, nil
}
