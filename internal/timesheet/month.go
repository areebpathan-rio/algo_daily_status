// Package timesheet turns the agent's BOD/NOON/EOD statuses into short daily
// "Activities Performed" lines and fills them into the Algorisys HRMS timesheet.
// See docs/specs/timesheet-integration.md.
package timesheet

import (
	"fmt"
	"strings"
	"time"
)

// YearMonth is a calendar month, e.g. 2026-11.
type YearMonth struct {
	Year  int
	Month time.Month
}

// MonthOf returns the YearMonth that contains t.
func MonthOf(t time.Time) YearMonth { return YearMonth{Year: t.Year(), Month: t.Month()} }

// String returns the month as YYYY-MM.
func (ym YearMonth) String() string { return fmt.Sprintf("%04d-%02d", ym.Year, int(ym.Month)) }

// Label returns the month as "November 2026".
func (ym YearMonth) Label() string { return fmt.Sprintf("%s %d", ym.Month, ym.Year) }

// IsZero reports whether ym is unset.
func (ym YearMonth) IsZero() bool { return ym.Year == 0 }

// Start returns midnight on the first day of the month in loc.
func (ym YearMonth) Start(loc *time.Location) time.Time {
	return time.Date(ym.Year, ym.Month, 1, 0, 0, 0, 0, loc)
}

// End returns midnight on the first day of the next month in loc.
func (ym YearMonth) End(loc *time.Location) time.Time { return ym.Start(loc).AddDate(0, 1, 0) }

// Contains reports whether the ISO date (YYYY-MM-DD) is in this month.
func (ym YearMonth) Contains(isoDate string) bool { return strings.HasPrefix(isoDate, ym.String()+"-") }

// After reports whether ym is a later month than other.
func (ym YearMonth) After(other YearMonth) bool {
	if ym.Year != other.Year {
		return ym.Year > other.Year
	}
	return ym.Month > other.Month
}

// ParseYearMonth parses YYYY-MM.
func ParseYearMonth(s string) (YearMonth, error) {
	t, err := time.Parse("2006-01", strings.TrimSpace(s))
	if err != nil {
		return YearMonth{}, fmt.Errorf("month must look like 2026-11, got %q", s)
	}
	return MonthOf(t), nil
}

// ShortDate formats an ISO date as "07-Nov".
func ShortDate(isoDate string) string {
	t, err := time.Parse("2006-01-02", isoDate)
	if err != nil {
		return isoDate
	}
	return t.Format("02-Jan")
}

// dayLabel formats an ISO date as "07-Nov (Sat)".
func dayLabel(isoDate string) string {
	t, err := time.Parse("2006-01-02", isoDate)
	if err != nil {
		return isoDate
	}
	return t.Format("02-Jan (Mon)")
}
