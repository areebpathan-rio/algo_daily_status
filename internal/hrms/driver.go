// Package hrms fills the Algorisys HRMS monthly timesheet through a dedicated Chrome
// profile over the DevTools protocol. It is a Go port of timesheet-sync's
// scripts/hrms.mjs: same login flow, same row detection, same result codes.
package hrms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"

	"algo-daily-status/internal/timesheet"
)

// ErrLoginRequired means the timesheet page was not reachable in time, usually because
// nobody finished the Google sign-in.
var ErrLoginRequired = errors.New("LOGIN_REQUIRED: the HRMS timesheet page was not reachable in time (not signed in?)")

// Config configures the driver.
type Config struct {
	HRMSURL      string // e.g. https://hrms.algorisys.com
	Email        string // company email for HRMS's own login form (never a password)
	TimesheetURL string // the person's timesheet page; found automatically when empty
	URLFile      string // where an automatically found timesheet URL is remembered
	ChromePath   string
	ProfileDir   string
	DebugPort    int
	LoginTimeout time.Duration
	SaveDelay    time.Duration
	DebugDir     string // where "inspect" writes page dumps
	Headless     bool   // tests only
	Logger       *slog.Logger
}

// Driver drives the HRMS timesheet page. It implements timesheet.Filler.
type Driver struct {
	cfg     Config
	origin  string
	started *os.Process
}

// Row is one "Activities" box on the timesheet page.
type Row struct {
	Index       int    `json:"index"`
	Date        string `json:"date"` // dd/mm/yyyy, empty if not found
	Value       string `json:"value"`
	Locked      bool   `json:"locked"`
	Placeholder string `json:"placeholder"`
}

// New returns a driver.
func New(cfg Config) (*Driver, error) {
	u, err := url.Parse(strings.TrimRight(cfg.HRMSURL, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid HRMS URL %q", cfg.HRMSURL)
	}
	if cfg.DebugPort == 0 {
		cfg.DebugPort = 9333
	}
	if cfg.LoginTimeout == 0 {
		cfg.LoginTimeout = 5 * time.Minute
	}
	if cfg.SaveDelay == 0 {
		cfg.SaveDelay = 1500 * time.Millisecond
	}
	if cfg.ProfileDir == "" {
		return nil, errors.New("Chrome profile folder is required")
	}
	if cfg.TimesheetURL == "" && cfg.URLFile != "" {
		cfg.TimesheetURL = loadSavedURL(cfg.URLFile)
	}
	return &Driver{cfg: cfg, origin: u.Scheme + "://" + u.Host}, nil
}

func (d *Driver) logf(msg string, args ...any) {
	if d.cfg.Logger != nil {
		d.cfg.Logger.Info("hrms: "+msg, args...)
	}
}

// TimesheetURL returns the timesheet page in use (configured or found).
func (d *Driver) TimesheetURL() string { return d.cfg.TimesheetURL }

func (d *Driver) isHRMS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme+"://"+u.Host == d.origin
}

func (d *Driver) isTimesheet(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && d.isHRMS(raw) && strings.HasPrefix(u.Path, "/timesheet")
}

func (d *Driver) startURL() string {
	if d.cfg.TimesheetURL != "" {
		return d.cfg.TimesheetURL
	}
	return d.origin + "/dashboard"
}

// session is an attached HRMS tab.
type session struct {
	ctx     context.Context
	cleanup func()
}

// open starts or attaches to the dedicated Chrome and returns a tab on the HRMS site,
// reusing an open HRMS tab when there is one.
func (d *Driver) open(ctx context.Context) (*session, error) {
	wsURL, err := d.ensureBrowser(ctx, d.startURL())
	if err != nil {
		return nil, err
	}
	allocCtx, cancelAlloc := remote.NewAllocator(ctx, wsURL)
	bctx, cancelBrowser := chromedp.NewContext(allocCtx)
	cleanupAll := func() { cancelBrowser(); cancelAlloc() }

	var targets []*targetInfo
	for i := 0; i < 10; i++ {
		infos, err := chromedp.Targets(bctx)
		if err != nil {
			cleanupAll()
			return nil, fmt.Errorf("connect to Chrome on port %d: %w", d.cfg.DebugPort, err)
		}
		targets = targets[:0]
		for _, t := range infos {
			if t.Type == "page" {
				targets = append(targets, &targetInfo{id: t.TargetID, url: t.URL})
			}
		}
		if len(targets) > 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}

	var pick *targetInfo
	for _, pass := range []func(string) bool{d.isTimesheet, d.isHRMS, func(u string) bool { return strings.Contains(u, "accounts.google.com") }} {
		for _, t := range targets {
			if pass(t.url) {
				pick = t
				break
			}
		}
		if pick != nil {
			break
		}
	}
	if pick == nil && len(targets) > 0 {
		pick = targets[0]
	}

	opts := []chromedp.ContextOption{chromedp.WithDetachOnCancel()}
	if pick != nil {
		opts = append(opts, chromedp.WithTargetID(pick.id))
	}
	tctx, cancelTab := chromedp.NewContext(bctx, opts...)
	if _, err := chromedp.Run(tctx, chromedp.Location()); err != nil {
		cancelTab()
		cleanupAll()
		return nil, fmt.Errorf("attach to the HRMS tab: %w", err)
	}
	d.showWindow(tctx, false)
	return &session{ctx: tctx, cleanup: func() { cancelTab(); cleanupAll() }}, nil
}

// showWindow restores the Chrome window if it is minimized and activates the HRMS tab.
// With raise, it minimizes and restores the window, which brings it in front of other
// windows on Windows (a background process may not simply take the focus).
func (d *Driver) showWindow(ctx context.Context, raise bool) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := chromedp.Do(c, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		win, err := cdp.Call(ctx, t, browser.GetWindowForTarget, browser.GetWindowForTargetParams{})
		if err != nil {
			return err
		}
		if raise {
			_, _ = cdp.Call(ctx, t, browser.SetWindowBounds, browser.SetWindowBoundsParams{WindowID: win.WindowID, Bounds: &browser.Bounds{WindowState: browser.WindowStateMinimized}})
			time.Sleep(300 * time.Millisecond)
		}
		if raise || (win.Bounds != nil && win.Bounds.WindowState == browser.WindowStateMinimized) {
			if _, err := cdp.Call(ctx, t, browser.SetWindowBounds, browser.SetWindowBoundsParams{WindowID: win.WindowID, Bounds: &browser.Bounds{WindowState: browser.WindowStateNormal}}); err != nil {
				return err
			}
		}
		_, err = cdp.Call(ctx, t, page.BringToFront, cdp.Empty{})
		return err
	}))
	if err != nil {
		d.logf("could not bring the Chrome window to the front", "err", err)
	}
}

type targetInfo struct {
	id  targetID
	url string
}

func eval[T any](ctx context.Context, timeout time.Duration, js string) (T, error) {
	c, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return chromedp.Run(c, chromedp.Evaluate[T](js))
}

func (d *Driver) location(ctx context.Context) string {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u, err := chromedp.Run(c, chromedp.Location())
	if err != nil {
		return ""
	}
	return u
}

func (d *Driver) navigate(ctx context.Context, u string) {
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_ = chromedp.Do(c, chromedp.Navigate(u)) // a slow page is fine: the loop below checks the result
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// timesheetPage waits until the tab shows the person's timesheet, submitting HRMS's own
// email login once and waiting for any Google sign-in the person has to finish.
func (d *Driver) timesheetPage(ctx context.Context, notify func(string)) error {
	deadline := time.Now().Add(d.cfg.LoginTimeout)
	toldUser, triedLogin := false, false
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		u := d.location(ctx)
		onHRMS := d.isHRMS(u)
		loginForm := false
		if onHRMS {
			loginForm, _ = eval[bool](ctx, 5*time.Second, loginFormJS)
		}

		if onHRMS && !loginForm {
			if d.cfg.TimesheetURL == "" {
				href, _ := eval[string](ctx, 5*time.Second, timesheetLinkJS)
				if href == "" {
					if err := sleepCtx(ctx, 2*time.Second); err != nil {
						return err
					}
					continue
				}
				d.cfg.TimesheetURL = d.origin + href
				d.saveURL()
				d.logf("found timesheet page", "url", d.cfg.TimesheetURL)
			}
			if !d.isTimesheet(u) {
				d.navigate(ctx, d.cfg.TimesheetURL)
			}
			if d.waitFor(ctx, monthPickerReadyJS, 8*time.Second) && d.isTimesheet(d.location(ctx)) {
				return nil
			}
		} else if !onHRMS && !strings.Contains(u, "google.com") {
			d.navigate(ctx, d.startURL())
		}

		// HRMS only asks for the email. Submit it once; Google's own sign-in is the person's.
		if loginForm && d.cfg.Email != "" && !triedLogin {
			triedLogin = true
			d.logf("submitting HRMS login form")
			res, err := eval[string](ctx, 5*time.Second, fmt.Sprintf("%s(%s)", submitLoginJS, jsString(d.cfg.Email)))
			if err != nil || res != "ok" {
				d.logf("could not submit the HRMS login form", "result", res, "err", err)
			}
			for i := 0; i < 10 && strings.Contains(d.location(ctx), "/ilogin"); i++ {
				_ = sleepCtx(ctx, time.Second)
			}
			_ = sleepCtx(ctx, 2*time.Second)
			continue
		}

		if !toldUser && (loginForm || strings.Contains(u, "accounts.google.com")) {
			toldUser = true
			d.showWindow(ctx, true)
			host, _ := os.Hostname()
			d.logf("waiting for the person to sign in", "url", redactURL(u), "login_form", loginForm, "email_submitted", triedLogin)
			notify(fmt.Sprintf("%s Please sign in to HRMS with Google in the Chrome window on the PC running the agent (%s). If you don't see it, look for Chrome on that PC's taskbar. I'm waiting up to %d minutes.",
				timesheet.MessagePrefix, host, int(d.cfg.LoginTimeout.Minutes())))
		}
		if err := sleepCtx(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return ErrLoginRequired
}

func (d *Driver) waitFor(ctx context.Context, js string, timeout time.Duration) bool {
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		if ok, err := eval[bool](ctx, 5*time.Second, js); err == nil && ok {
			return true
		}
		if sleepCtx(ctx, 500*time.Millisecond) != nil {
			return false
		}
	}
	return false
}

type pickers struct {
	MI    int    `json:"mi"`
	YI    int    `json:"yi"`
	Month string `json:"month"`
	Year  string `json:"year"`
}

// ensureMonth switches the month/year dropdowns to ym and waits for its rows.
func (d *Driver) ensureMonth(ctx context.Context, ym timesheet.YearMonth) error {
	p, err := eval[pickers](ctx, 10*time.Second, findPickersJS)
	if err != nil {
		return fmt.Errorf("read the month dropdowns: %w", err)
	}
	if p.MI < 0 || p.YI < 0 {
		return errors.New(`could not find the month/year dropdowns on the timesheet page. Run "status-agent --timesheet inspect" and update internal/hrms/page.go`)
	}
	wantMonth, wantYear := ym.Month.String(), fmt.Sprintf("%d", ym.Year)
	if p.Month != wantMonth || p.Year != wantYear {
		if p.Year != wantYear {
			if ok, _ := eval[bool](ctx, 5*time.Second, fmt.Sprintf("%s(%d, %s)", selectOptionJS, p.YI, jsString(wantYear))); !ok {
				return fmt.Errorf("the timesheet year list has no %s", wantYear)
			}
		}
		if p.Month != wantMonth {
			if ok, _ := eval[bool](ctx, 5*time.Second, fmt.Sprintf("%s(%d, %s)", selectOptionJS, p.MI, jsString(wantMonth))); !ok {
				return fmt.Errorf("the timesheet month list has no %s", wantMonth)
			}
		}
		if err := sleepCtx(ctx, 3*time.Second); err != nil {
			return err
		}
		p, err = eval[pickers](ctx, 10*time.Second, findPickersJS)
		if err != nil || p.Month != wantMonth || p.Year != wantYear {
			return fmt.Errorf("the timesheet is not showing %s. Switch the dropdowns in Chrome and retry", ym.Label())
		}
	}
	first := fmt.Sprintf("01/%02d/%d", int(ym.Month), ym.Year)
	if !d.waitFor(ctx, fmt.Sprintf("%s(%s)", textPresentJS, jsString(first)), 20*time.Second) {
		return fmt.Errorf("the %s rows did not load. Nothing was changed on this step; retry, or run inspect", ym.Label())
	}
	return sleepCtx(ctx, 1500*time.Millisecond)
}

func (d *Driver) tagRows(ctx context.Context) ([]Row, error) {
	rows, err := eval[[]Row](ctx, 15*time.Second, tagRowsJS)
	if err != nil {
		return nil, fmt.Errorf("read the timesheet rows: %w", err)
	}
	return rows, nil
}

func findRow(rows []Row, dmy string) *Row {
	for i := range rows {
		if rows[i].Date == dmy {
			return &rows[i]
		}
	}
	return nil
}

// Fill implements timesheet.Filler. Only the Activities box of each date is touched;
// client, project and in/out times are left to HRMS. It never submits the timesheet.
func (d *Driver) Fill(ctx context.Context, ym timesheet.YearMonth, entries []timesheet.FillEntry, known []string, opts timesheet.FillOptions, notify func(string)) (timesheet.FillReport, error) {
	var report timesheet.FillReport
	if notify == nil {
		notify = func(string) {}
	}
	s, err := d.open(ctx)
	if err != nil {
		return report, err
	}
	defer s.cleanup()
	if err := d.timesheetPage(s.ctx, notify); err != nil {
		return report, err
	}
	if err := d.ensureMonth(s.ctx, ym); err != nil {
		return report, err
	}

	filled := map[string]string{}
	for _, e := range entries {
		dmy := isoToDMY(e.Date)
		rows, err := d.tagRows(s.ctx)
		if err != nil {
			return report, err
		}
		row := findRow(rows, dmy)
		var st string
		switch {
		case row == nil:
			st = timesheet.StatusNoRow
		case row.Locked:
			st = timesheet.StatusLocked
		case norm(row.Value) == norm(e.Text):
			st = timesheet.StatusAlready
		case norm(row.Value) != "" && !opts.Overwrite[e.Date]:
			st = timesheet.StatusHasOtherText
		case opts.DryRun:
			st = timesheet.StatusWouldFill
		default:
			if err := d.typeInto(s.ctx, dmy, e.Text); err != nil {
				return report, fmt.Errorf("type into %s: %w", timesheet.ShortDate(e.Date), err)
			}
			st = timesheet.StatusFilled
			filled[e.Date] = e.Text
		}
		existing := ""
		if row != nil {
			existing = norm(row.Value)
		}
		report.Results = append(report.Results, timesheet.DayResult{Date: e.Date, Status: st, Existing: existing})
		d.logf("row", "date", dmy, "status", st)
	}

	if !opts.DryRun && len(report.Results) > 0 {
		// Reload and confirm HRMS's auto-save really kept the text.
		c, cancel := context.WithTimeout(s.ctx, 60*time.Second)
		_ = chromedp.Do(c, chromedp.Reload())
		cancel()
		if !d.waitFor(s.ctx, monthPickerReadyJS, 20*time.Second) {
			return report, errors.New("the timesheet page did not come back after reload")
		}
		if err := d.ensureMonth(s.ctx, ym); err != nil {
			return report, err
		}
		after, err := d.tagRows(s.ctx)
		if err != nil {
			return report, err
		}
		for i, r := range report.Results {
			if r.Status != timesheet.StatusFilled {
				continue
			}
			if row := findRow(after, isoToDMY(r.Date)); row == nil || norm(row.Value) != norm(filled[r.Date]) {
				report.Results[i].Status = timesheet.StatusNotSaved
			}
		}
		// Rows that were ALREADY right stay right; re-check them too.
		for i, r := range report.Results {
			if r.Status != timesheet.StatusAlready {
				continue
			}
			if row := findRow(after, isoToDMY(r.Date)); row == nil {
				report.Results[i].Status = timesheet.StatusNotSaved
			}
		}
	}

	rows, err := d.tagRows(s.ctx)
	if err == nil {
		knownSet := map[string]bool{}
		for _, k := range known {
			knownSet[isoToDMY(k)] = true
		}
		seen := map[string]bool{}
		for _, r := range rows {
			if r.Date != "" && !knownSet[r.Date] && norm(r.Value) == "" && !seen[r.Date] {
				seen[r.Date] = true
				report.EmptyRows = append(report.EmptyRows, dmyToISO(r.Date))
			}
		}
	}
	return report, nil
}

// typeInto replaces a row's Activities text and lets HRMS auto-save it.
func (d *Driver) typeInto(ctx context.Context, dmy, text string) error {
	ok, err := eval[bool](ctx, 5*time.Second, fmt.Sprintf("%s(%s)", focusRowJS, jsString(dmy)))
	if err != nil || !ok {
		return fmt.Errorf("could not focus the Activities box: %v", err)
	}
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	err = chromedp.Do(c, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, input.InsertText, input.InsertTextParams{Text: text})
		return err
	}))
	cancel()
	if err != nil {
		return err
	}
	if _, err := eval[bool](ctx, 5*time.Second, fmt.Sprintf("%s(%s)", commitRowJS, jsString(dmy))); err != nil {
		return err
	}
	return sleepCtx(ctx, d.cfg.SaveDelay)
}

// Open starts Chrome and waits until the timesheet page is reachable (logging in if needed).
func (d *Driver) Open(ctx context.Context, notify func(string)) (string, error) {
	s, err := d.open(ctx)
	if err != nil {
		return "", err
	}
	defer s.cleanup()
	if err := d.timesheetPage(s.ctx, notify); err != nil {
		return "", err
	}
	return d.location(s.ctx), nil
}

// Read returns the rows of a month as they are in HRMS now.
func (d *Driver) Read(ctx context.Context, ym timesheet.YearMonth, notify func(string)) ([]Row, error) {
	s, err := d.open(ctx)
	if err != nil {
		return nil, err
	}
	defer s.cleanup()
	if err := d.timesheetPage(s.ctx, notify); err != nil {
		return nil, err
	}
	if err := d.ensureMonth(s.ctx, ym); err != nil {
		return nil, err
	}
	return d.tagRows(s.ctx)
}

// Inspect writes the page structure, HTML and a screenshot to DebugDir.
func (d *Driver) Inspect(ctx context.Context, notify func(string)) (string, error) {
	s, err := d.open(ctx)
	if err != nil {
		return "", err
	}
	defer s.cleanup()
	if err := d.timesheetPage(s.ctx, notify); err != nil {
		return "", err
	}
	dir := d.cfg.DebugDir
	if dir == "" {
		dir = filepath.Join(filepath.Dir(d.cfg.ProfileDir), "hrms-debug")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	info, err := eval[map[string]any](s.ctx, 15*time.Second, inspectJS)
	if err != nil {
		return "", err
	}
	rows, _ := d.tagRows(s.ctx)
	info["rows"] = rows
	data, _ := json.MarshalIndent(info, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "inspect.json"), data, 0644); err != nil {
		return "", err
	}
	c, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	defer cancel()
	if html, err := eval[string](s.ctx, 20*time.Second, `document.documentElement.outerHTML`); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "page.html"), []byte(html), 0644)
	}
	if png, err := chromedp.Run(c, chromedp.CaptureScreenshot()); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "page.png"), png, 0644)
	}
	mapped := 0
	for _, r := range rows {
		if r.Date != "" {
			mapped++
		}
	}
	return fmt.Sprintf("url: %v\ntextareas: %v\nrows mapped to a date: %d/%d\nDetails written to %s", info["url"], info["textareaCount"], mapped, len(rows), dir), nil
}

func (d *Driver) saveURL() {
	if d.cfg.URLFile == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(d.cfg.URLFile), 0755)
	data, _ := json.MarshalIndent(map[string]string{"timesheetUrl": d.cfg.TimesheetURL}, "", "  ")
	_ = os.WriteFile(d.cfg.URLFile, append(data, '\n'), 0644)
}

func loadSavedURL(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var v struct {
		TimesheetURL string `json:"timesheetUrl"`
	}
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	return v.TimesheetURL
}

func isoToDMY(iso string) string {
	p := strings.Split(iso, "-")
	if len(p) != 3 {
		return iso
	}
	return p[2] + "/" + p[1] + "/" + p[0]
}

func dmyToISO(dmy string) string {
	p := strings.Split(dmy, "/")
	if len(p) != 3 {
		return dmy
	}
	return p[2] + "-" + p[1] + "-" + p[0]
}

// norm compares box contents the way hrms.mjs does: trimmed non-empty lines.
func norm(s string) string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

type targetID = target.ID

// redactURL drops the query string (Google sign-in URLs carry long tokens) for logs.
func redactURL(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		return raw[:i]
	}
	return raw
}
