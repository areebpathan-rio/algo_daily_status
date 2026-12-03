package hrms

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"algo-daily-status/internal/timesheet"
)

// fakeHRMS mimics the parts of the Algorisys HRMS that the driver uses: an email-only
// login form, a sidebar link to the person's timesheet, month/year dropdowns and one row
// per date with an auto-saving "Activities" textarea.
type fakeHRMS struct {
	mu       sync.Mutex
	email    string
	saved    map[string]string // dd/mm/yyyy -> text
	locked   map[string]bool
	noRow    map[string]bool
	dropSave map[string]bool // saves silently ignored (to produce NOT_SAVED)
	logins   int
}

const fakeTimesheetPage = `<!DOCTYPE html><html><body>
<nav><a href="/timesheet/abc-123">My Timesheet</a></nav>
<h3>TIMESHEET FOR TEST USER</h3>
<select id="m"><option value="1">January</option><option value="2">February</option><option value="3">March</option>
<option value="4">April</option><option value="5">May</option><option value="6">June</option><option value="7">July</option>
<option value="8">August</option><option value="9">September</option><option value="10">October</option>
<option value="11">November</option><option value="12" selected>December</option></select>
<select id="y"><option>2025</option><option selected>2026</option><option>2027</option></select>
<table id="rows"></table>
<script>
async function load() {
  const m = document.getElementById('m').value, y = document.getElementById('y').value;
  const res = await fetch('/api/rows?m=' + m + '&y=' + y);
  const rows = await res.json();
  const t = document.getElementById('rows');
  t.innerHTML = '';
  for (const r of rows) {
    const tr = document.createElement('tr');
    tr.innerHTML = '<td>' + r.date + '</td><td>Client X</td><td><textarea placeholder="Activities"></textarea></td>';
    const ta = tr.querySelector('textarea');
    ta.value = r.value;
    if (r.locked) ta.disabled = true;
    ta.addEventListener('change', () => fetch('/api/save', { method: 'POST', body: JSON.stringify({ date: r.date, value: ta.value }) }));
    t.appendChild(tr);
  }
}
document.getElementById('m').addEventListener('change', load);
document.getElementById('y').addEventListener('change', load);
setTimeout(load, 300);
</script></body></html>`

const fakeLoginPage = `<!DOCTYPE html><html><body>
<form action="/ilogin" method="post"><input type="email" name="email" placeholder="Enter your email"><button type="submit">Login</button></form>
</body></html>`

func (f *fakeHRMS) handler() http.Handler {
	mux := http.NewServeMux()
	loggedIn := func(r *http.Request) bool { c, err := r.Cookie("sid"); return err == nil && c.Value == "ok" }
	mux.HandleFunc("/ilogin", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.FormValue("email") == f.email {
				f.mu.Lock()
				f.logins++
				f.mu.Unlock()
				http.SetCookie(w, &http.Cookie{Name: "sid", Value: "ok", Path: "/"})
				http.Redirect(w, r, "/dashboard", http.StatusFound)
				return
			}
		}
		_, _ = w.Write([]byte(fakeLoginPage))
	})
	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		if !loggedIn(r) {
			http.Redirect(w, r, "/ilogin", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`<html><body><nav><a href="/timesheet/abc-123">My Timesheet</a></nav>Dashboard</body></html>`))
	})
	mux.HandleFunc("/timesheet/", func(w http.ResponseWriter, r *http.Request) {
		if !loggedIn(r) {
			http.Redirect(w, r, "/ilogin", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(fakeTimesheetPage))
	})
	mux.HandleFunc("/api/rows", func(w http.ResponseWriter, r *http.Request) {
		var m, y int
		fmt.Sscan(r.URL.Query().Get("m"), &m)
		fmt.Sscan(r.URL.Query().Get("y"), &y)
		f.mu.Lock()
		defer f.mu.Unlock()
		type row struct {
			Date   string `json:"date"`
			Value  string `json:"value"`
			Locked bool   `json:"locked"`
		}
		var rows []row
		for d := 1; d <= 10; d++ {
			dmy := fmt.Sprintf("%02d/%02d/%d", d, m, y)
			if f.noRow[dmy] {
				continue
			}
			rows = append(rows, row{Date: dmy, Value: f.saved[dmy], Locked: f.locked[dmy]})
		}
		_ = json.NewEncoder(w).Encode(rows)
	})
	mux.HandleFunc("/api/save", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Date, Value string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.dropSave[body.Date] {
			f.saved[body.Date] = body.Value
		}
	})
	return mux
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestDriverFillsFakeHRMS(t *testing.T) {
	if testing.Short() {
		t.Skip("starts Chrome")
	}
	if _, err := FindChrome(""); err != nil {
		t.Skip("Chrome not installed: ", err)
	}
	f := &fakeHRMS{
		email:    "someone@example.com",
		saved:    map[string]string{"03/11/2026": "Something typed by hand", "04/11/2026": "Tested ITR flow"},
		locked:   map[string]bool{"09/11/2026": true},
		noRow:    map[string]bool{"08/11/2026": true},
		dropSave: map[string]bool{"10/11/2026": true},
	}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()

	profile, err := os.MkdirTemp("", "hrms-profile-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(profile)
	urlFile := profile + "-url.json"
	defer os.Remove(urlFile)

	d, err := New(Config{
		HRMSURL: srv.URL, Email: f.email, ProfileDir: profile, URLFile: urlFile, DebugPort: freePort(t),
		LoginTimeout: 60 * time.Second, SaveDelay: 300 * time.Millisecond, Headless: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.CloseStartedBrowser()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	ym := timesheet.YearMonth{Year: 2026, Month: time.November}
	entries := []timesheet.FillEntry{
		{Date: "2026-11-02", Text: "Fixed PO-to-SO dates\nTested receipt goods"},
		{Date: "2026-11-03", Text: "Deployed hotfix"},
		{Date: "2026-11-04", Text: "Tested ITR flow"},
		{Date: "2026-11-08", Text: "Worked on reports"},
		{Date: "2026-11-09", Text: "Reviewed PR #12"},
		{Date: "2026-11-10", Text: "Updated docs"},
	}
	known := []string{"2026-11-02", "2026-11-03", "2026-11-04", "2026-11-08", "2026-11-09", "2026-11-10"}
	var notes []string
	report, err := d.Fill(ctx, ym, entries, known, timesheet.FillOptions{}, func(s string) { notes = append(notes, s) })
	if err != nil {
		t.Fatalf("Fill: %v (notes %q)", err, notes)
	}
	got := map[string]string{}
	for _, r := range report.Results {
		got[r.Date] = r.Status
	}
	want := map[string]string{
		"2026-11-02": timesheet.StatusFilled,
		"2026-11-03": timesheet.StatusHasOtherText,
		"2026-11-04": timesheet.StatusAlready,
		"2026-11-08": timesheet.StatusNoRow,
		"2026-11-09": timesheet.StatusLocked,
		"2026-11-10": timesheet.StatusNotSaved,
	}
	for date, st := range want {
		if got[date] != st {
			t.Errorf("%s: status %s, want %s", date, got[date], st)
		}
	}
	if strings.Join(report.EmptyRows, ",") != "2026-11-01,2026-11-05,2026-11-06,2026-11-07" {
		t.Errorf("EmptyRows = %v", report.EmptyRows)
	}
	f.mu.Lock()
	saved2 := f.saved["02/11/2026"]
	logins := f.logins
	f.mu.Unlock()
	if saved2 != "Fixed PO-to-SO dates\nTested receipt goods" {
		t.Errorf("saved text for 02/11 = %q", saved2)
	}
	if logins != 1 {
		t.Errorf("logins = %d, want 1 (email form submitted once)", logins)
	}
	if !strings.HasSuffix(loadSavedURL(urlFile), "/timesheet/abc-123") {
		t.Errorf("timesheet URL not remembered: %q", loadSavedURL(urlFile))
	}

	// Second run: overwrite 03-Nov, which had other text. The open Chrome is reused.
	report, err = d.Fill(ctx, ym, entries[1:2], known, timesheet.FillOptions{Overwrite: map[string]bool{"2026-11-03": true}}, nil)
	if err != nil {
		t.Fatalf("Fill overwrite: %v", err)
	}
	if len(report.Results) != 1 || report.Results[0].Status != timesheet.StatusFilled {
		t.Fatalf("overwrite results = %+v", report.Results)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saved["03/11/2026"] != "Deployed hotfix" {
		t.Errorf("03/11 after overwrite = %q", f.saved["03/11/2026"])
	}

	// Dry run types nothing.
	f.saved["05/11/2026"] = ""
	f.mu.Unlock()
	report, err = d.Fill(ctx, ym, []timesheet.FillEntry{{Date: "2026-11-05", Text: "Planned sprint"}}, known, timesheet.FillOptions{DryRun: true}, nil)
	f.mu.Lock()
	if err != nil || len(report.Results) != 1 || report.Results[0].Status != timesheet.StatusWouldFill || f.saved["05/11/2026"] != "" {
		t.Errorf("dry run: err=%v results=%+v saved=%q", err, report.Results, f.saved["05/11/2026"])
	}
}
