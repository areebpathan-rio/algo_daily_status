package hrms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// FindChrome returns the Chrome executable: the configured path, or the usual install
// locations for this OS.
func FindChrome(configured string) (string, error) {
	if configured != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", fmt.Errorf("Chrome not found at %q (Chrome Path setting): %w", configured, err)
		}
		return configured, nil
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		pf := envOr("PROGRAMFILES", `C:\Program Files`)
		pf86 := envOr("PROGRAMFILES(X86)", `C:\Program Files (x86)`)
		candidates = []string{
			filepath.Join(pf, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(pf86, `Google\Chrome\Application\chrome.exe`),
		}
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			candidates = append(candidates, filepath.Join(la, `Google\Chrome\Application\chrome.exe`))
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			filepath.Join(home, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome"),
		}
	default:
		candidates = []string{"/usr/bin/google-chrome", "/usr/bin/google-chrome-stable", "/usr/bin/chromium", "/usr/bin/chromium-browser"}
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", errors.New("Google Chrome not found. Install it, or set Chrome Path in the agent settings")
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

type versionInfo struct {
	Browser string `json:"Browser"`
	WSURL   string `json:"webSocketDebuggerUrl"`
}

// probe returns Chrome's DevTools info if something answers on the debugging port.
func probe(ctx context.Context, port int) (versionInfo, bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/json/version", port), nil)
	if err != nil {
		return versionInfo{}, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return versionInfo{}, false
	}
	defer resp.Body.Close()
	var v versionInfo
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || v.WSURL == "" {
		return versionInfo{}, false
	}
	return v, true
}

// ensureBrowser returns the DevTools websocket URL of the dedicated Chrome, starting it
// with the HRMS profile if it is not running yet. Chrome is left running afterwards so
// the HRMS login is kept.
func (d *Driver) ensureBrowser(ctx context.Context, startURL string) (string, error) {
	if v, ok := probe(ctx, d.cfg.DebugPort); ok {
		d.logf("reusing the Chrome already running on the debug port", "port", d.cfg.DebugPort, "browser", v.Browser)
		return v.WSURL, nil
	}
	exe, err := FindChrome(d.cfg.ChromePath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(d.cfg.ProfileDir, 0755); err != nil {
		return "", fmt.Errorf("create Chrome profile folder: %w", err)
	}
	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", d.cfg.DebugPort),
		"--user-data-dir=" + d.cfg.ProfileDir,
		"--no-first-run",
		"--no-default-browser-check",
	}
	if d.cfg.Headless {
		args = append(args, "--headless=new", "--disable-gpu")
	}
	args = append(args, startURL)
	d.logf("starting Chrome", "exe", exe, "port", d.cfg.DebugPort, "profile", d.cfg.ProfileDir)
	cmd := exec.Command(exe, args...)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("could not start Chrome at %q: %w. Set the right Chrome Path in the agent settings", exe, err)
	}
	d.started = cmd.Process
	d.logf("Chrome started", "pid", cmd.Process.Pid)

	for i := 0; i < 30; i++ {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
		if v, ok := probe(ctx, d.cfg.DebugPort); ok {
			d.logf("Chrome is ready", "browser", v.Browser)
			return v.WSURL, nil
		}
	}
	return "", fmt.Errorf("Chrome started but its debugging port %d never opened. Usually a Chrome window using the HRMS profile (%s) is already open without it; close that window and retry. If another app uses port %d, change the HRMS Chrome debug port setting",
		d.cfg.DebugPort, d.cfg.ProfileDir, d.cfg.DebugPort)
}

// CloseStartedBrowser stops a Chrome that this driver started. The agent never calls it,
// so the HRMS login stays open between fills; tests use it to clean up.
func (d *Driver) CloseStartedBrowser() {
	if d.started != nil {
		_ = d.started.Kill()
		_, _ = d.started.Wait()
		d.started = nil
	}
}
