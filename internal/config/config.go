package config

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTokenFile       = "token.json"
	defaultStateFile       = "state.json"
	defaultHistoryFile     = "ALGO_Daily_Status_History.md"
	defaultLogDir          = "logs"
	defaultTimezone        = "Asia/Kolkata"
	defaultMorningTime     = "10:00"
	defaultNoonTime        = "13:00"
	defaultEODTime         = "18:30"
	defaultSnoozeMinutes   = 10
	defaultFallbackMinutes = 5
	defaultPriority        = "M"
	defaultPollIntervalSec = 15
	minPollIntervalSec     = 5
	maxPollIntervalSec     = 300
	minIntervalMinutes     = 1
	maxIntervalMinutes     = 60
	maxEnvLineBytes        = 8192

	defaultHRMSURL             = "https://hrms.algorisys.com"
	defaultHRMSDebugPort       = 9333
	defaultHRMSProfileDir      = "hrms-chrome-profile"
	defaultTimesheetDir        = "timesheets"
	defaultStatusLogDir        = "status-log"
	defaultHRMSLoginTimeoutSec = 300
	defaultHRMSSaveDelayMS     = 1500
)

// Config holds validated runtime configuration for the portable status agent.
type Config struct {
	Name               string `json:"name"`
	EmailID            string `json:"email_id"`
	ClientID           string `json:"oauth_client_id"`
	ClientSecret       string `json:"oauth_client_secret"`
	SpaceID            string `json:"space_chat_id"`
	TokenFile          string `json:"json_token_file"`
	WebhookURL         string `json:"webhook_link"`
	MorningTime        string `json:"morning_status_time"`
	NoonTime           string `json:"noon_status_time"`
	EODTime            string `json:"eod_status_time"`
	SnoozeMinutes      int    `json:"snooze_interval_minutes"`
	FallbackMinutes    int    `json:"fallback_time_minutes"`
	Timezone           string `json:"timezone"`
	GrammarCheck       bool   `json:"grammar_check"`
	RephraseCheck      bool   `json:"rephrase_check"`
	DefaultPriority    string `json:"task_default_priority"`
	AskNextDaySchedule bool   `json:"ask_for_next_day_schedule"`
	BackgroundRun      bool   `json:"background_run"`
	LogLocation        string `json:"log_location"`
	StateFile          string `json:"state_file"`
	HistoryFile        string `json:"history_file"`
	PollIntervalSec    int    `json:"poll_interval_seconds"`

	// HRMS timesheet fill (see docs/specs/timesheet-integration.md).
	TimesheetEnabled    bool   `json:"timesheet_enabled"`
	HRMSURL             string `json:"hrms_url"`
	HRMSEmail           string `json:"hrms_email"`
	HRMSTimesheetURL    string `json:"hrms_timesheet_url"`
	ChromePath          string `json:"chrome_path"`
	HRMSProfileDir      string `json:"hrms_profile_dir"`
	HRMSDebugPort       int    `json:"hrms_debug_port"`
	TimesheetDir        string `json:"timesheet_dir"`
	StatusLogDir        string `json:"status_log_dir"`
	HRMSLoginTimeoutSec int    `json:"hrms_login_timeout_sec"`
	HRMSSaveDelayMS     int    `json:"hrms_save_delay_ms"`

	Location     *time.Location `json:"-"`
	PollInterval time.Duration  `json:"-"`
}

// Default returns a Config populated with portable defaults relative to baseDir.
func Default(baseDir string) Config {
	return Config{
		TokenFile:          filepath.Join(baseDir, defaultTokenFile),
		StateFile:          filepath.Join(baseDir, defaultStateFile),
		HistoryFile:        filepath.Join(baseDir, defaultHistoryFile),
		LogLocation:        filepath.Join(baseDir, defaultLogDir),
		MorningTime:        defaultMorningTime,
		NoonTime:           defaultNoonTime,
		EODTime:            defaultEODTime,
		SnoozeMinutes:      defaultSnoozeMinutes,
		FallbackMinutes:    defaultFallbackMinutes,
		Timezone:           defaultTimezone,
		GrammarCheck:       true,
		RephraseCheck:      true,
		DefaultPriority:    defaultPriority,
		AskNextDaySchedule: true,
		BackgroundRun:      true,
		PollIntervalSec:    defaultPollIntervalSec,

		TimesheetEnabled:    true,
		HRMSURL:             defaultHRMSURL,
		HRMSProfileDir:      filepath.Join(baseDir, defaultHRMSProfileDir),
		HRMSDebugPort:       defaultHRMSDebugPort,
		TimesheetDir:        filepath.Join(baseDir, defaultTimesheetDir),
		StatusLogDir:        filepath.Join(baseDir, defaultStatusLogDir),
		HRMSLoginTimeoutSec: defaultHRMSLoginTimeoutSec,
		HRMSSaveDelayMS:     defaultHRMSSaveDelayMS,
	}
}

// EffectiveHRMSEmail returns the HRMS login email, falling back to the profile email.
func (c Config) EffectiveHRMSEmail() string {
	if strings.TrimSpace(c.HRMSEmail) != "" {
		return strings.TrimSpace(c.HRMSEmail)
	}
	return strings.TrimSpace(c.EmailID)
}

// ResolveTimesheetPaths makes the timesheet-related paths absolute relative to baseDir,
// filling in defaults for empty values.
func (c *Config) ResolveTimesheetPaths(baseDir string) {
	c.HRMSProfileDir = ResolvePath(baseDir, orDefault(c.HRMSProfileDir, defaultHRMSProfileDir))
	c.TimesheetDir = ResolvePath(baseDir, orDefault(c.TimesheetDir, defaultTimesheetDir))
	c.StatusLogDir = ResolvePath(baseDir, orDefault(c.StatusLogDir, defaultStatusLogDir))
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// ResolveBaseDir returns the executable's directory (or working directory during go run/test).
func ResolveBaseDir() string {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		if !strings.Contains(strings.ToLower(dir), "go-build") && !strings.Contains(strings.ToLower(dir), `\temp\`) {
			return dir
		}
	}
	wd, err := os.Getwd()
	if err == nil {
		return wd
	}
	return "."
}

// ResolvePath resolves p relative to baseDir if p is not already absolute.
func ResolvePath(baseDir, p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	return filepath.Join(baseDir, trimmed)
}

// Validate checks all required fields, time formats, and numeric ranges.
func (c *Config) Validate(requireCredentials bool) error {
	c.Name = strings.TrimSpace(c.Name)
	c.EmailID = strings.TrimSpace(c.EmailID)
	c.ClientID = strings.TrimSpace(c.ClientID)
	c.ClientSecret = strings.TrimSpace(c.ClientSecret)
	c.SpaceID = strings.TrimSpace(c.SpaceID)
	c.WebhookURL = strings.TrimSpace(c.WebhookURL)
	c.TokenFile = strings.TrimSpace(c.TokenFile)
	c.StateFile = strings.TrimSpace(c.StateFile)
	c.HistoryFile = strings.TrimSpace(c.HistoryFile)
	c.LogLocation = strings.TrimSpace(c.LogLocation)

	if requireCredentials {
		if c.ClientID == "" {
			return errors.New("GOOGLE_CLIENT_ID / OAuth Client ID is required")
		}
		if c.ClientSecret == "" {
			return errors.New("GOOGLE_CLIENT_SECRET / OAuth Client Secret is required")
		}
		if c.SpaceID == "" {
			return errors.New("GOOGLE_CHAT_SPACE_ID / Space Chat ID is required")
		}
	}
	if c.SpaceID != "" && !strings.HasPrefix(c.SpaceID, "spaces/") {
		return fmt.Errorf("Space Chat ID must start with 'spaces/', got %q", c.SpaceID)
	}

	if c.MorningTime == "" {
		c.MorningTime = defaultMorningTime
	}
	if _, _, err := ParseHHMM(c.MorningTime); err != nil {
		return fmt.Errorf("Morning Status Time: %w", err)
	}
	if c.NoonTime == "" {
		c.NoonTime = defaultNoonTime
	}
	if _, _, err := ParseHHMM(c.NoonTime); err != nil {
		return fmt.Errorf("Noon Status Time: %w", err)
	}
	if c.EODTime == "" {
		c.EODTime = defaultEODTime
	}
	if _, _, err := ParseHHMM(c.EODTime); err != nil {
		return fmt.Errorf("EOD Status Time: %w", err)
	}

	if c.SnoozeMinutes == 0 {
		c.SnoozeMinutes = defaultSnoozeMinutes
	}
	if c.SnoozeMinutes < minIntervalMinutes || c.SnoozeMinutes > maxIntervalMinutes {
		return fmt.Errorf("Snooze Interval must be between %d and %d minutes", minIntervalMinutes, maxIntervalMinutes)
	}

	if c.FallbackMinutes == 0 {
		c.FallbackMinutes = defaultFallbackMinutes
	}
	if c.FallbackMinutes < minIntervalMinutes || c.FallbackMinutes > maxIntervalMinutes {
		return fmt.Errorf("Fallback Time must be between %d and %d minutes", minIntervalMinutes, maxIntervalMinutes)
	}

	if c.Timezone == "" {
		c.Timezone = defaultTimezone
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return fmt.Errorf("invalid Time Zone %q: %w", c.Timezone, err)
	}
	c.Location = loc

	c.DefaultPriority = strings.ToUpper(strings.TrimSpace(c.DefaultPriority))
	if c.DefaultPriority == "" {
		c.DefaultPriority = defaultPriority
	}
	switch c.DefaultPriority {
	case "H", "M", "L":
	default:
		return fmt.Errorf("Task Default Priority must be H, M, or L, got %q", c.DefaultPriority)
	}

	if c.PollIntervalSec == 0 {
		c.PollIntervalSec = defaultPollIntervalSec
	}
	if c.PollIntervalSec < minPollIntervalSec || c.PollIntervalSec > maxPollIntervalSec {
		return fmt.Errorf("POLL_INTERVAL_SECONDS must be between %d and %d, got %d", minPollIntervalSec, maxPollIntervalSec, c.PollIntervalSec)
	}
	c.PollInterval = time.Duration(c.PollIntervalSec) * time.Second

	if c.TokenFile == "" {
		c.TokenFile = defaultTokenFile
	}
	if c.StateFile == "" {
		c.StateFile = defaultStateFile
	}
	if c.HistoryFile == "" {
		c.HistoryFile = defaultHistoryFile
	}
	if c.LogLocation == "" {
		c.LogLocation = defaultLogDir
	}

	c.HRMSURL = strings.TrimRight(strings.TrimSpace(c.HRMSURL), "/")
	if c.HRMSURL == "" {
		c.HRMSURL = defaultHRMSURL
	}
	if u, err := url.Parse(c.HRMSURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("HRMS URL must be an http(s) address, got %q", c.HRMSURL)
	}
	c.HRMSEmail = strings.TrimSpace(c.HRMSEmail)
	c.HRMSTimesheetURL = strings.TrimSpace(c.HRMSTimesheetURL)
	c.ChromePath = strings.TrimSpace(c.ChromePath)
	c.HRMSProfileDir = orDefault(strings.TrimSpace(c.HRMSProfileDir), defaultHRMSProfileDir)
	c.TimesheetDir = orDefault(strings.TrimSpace(c.TimesheetDir), defaultTimesheetDir)
	c.StatusLogDir = orDefault(strings.TrimSpace(c.StatusLogDir), defaultStatusLogDir)
	if c.HRMSDebugPort == 0 {
		c.HRMSDebugPort = defaultHRMSDebugPort
	}
	if c.HRMSDebugPort < 1024 || c.HRMSDebugPort > 65535 {
		return fmt.Errorf("HRMS Chrome debug port must be between 1024 and 65535, got %d", c.HRMSDebugPort)
	}
	if c.HRMSLoginTimeoutSec == 0 {
		c.HRMSLoginTimeoutSec = defaultHRMSLoginTimeoutSec
	}
	if c.HRMSLoginTimeoutSec < 10 || c.HRMSLoginTimeoutSec > 1800 {
		return fmt.Errorf("HRMS login timeout must be between 10 and 1800 seconds, got %d", c.HRMSLoginTimeoutSec)
	}
	if c.HRMSSaveDelayMS == 0 {
		c.HRMSSaveDelayMS = defaultHRMSSaveDelayMS
	}
	if c.HRMSSaveDelayMS < 100 || c.HRMSSaveDelayMS > 30000 {
		return fmt.Errorf("HRMS save delay must be between 100 and 30000 ms, got %d", c.HRMSSaveDelayMS)
	}

	return nil
}

// legacyHistoryFile is the history file name used before the IFB -> ALGO rename.
const legacyHistoryFile = "IFB_Daily_Status_History.md"

// MigrateLegacyHistory renames a pre-rename IFB_Daily_Status_History.md in the same folder to the
// default ALGO name, so carry-forward history survives the upgrade. It only acts when historyPath
// uses the default name and does not exist yet. It reports whether a file was renamed.
func MigrateLegacyHistory(historyPath string) (bool, error) {
	if filepath.Base(historyPath) != defaultHistoryFile {
		return false, nil
	}
	if _, err := os.Stat(historyPath); err == nil || !errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	legacy := filepath.Join(filepath.Dir(historyPath), legacyHistoryFile)
	if _, err := os.Stat(legacy); err != nil {
		return false, nil
	}
	if err := os.Rename(legacy, historyPath); err != nil {
		return false, fmt.Errorf("rename %s to %s: %w", legacy, historyPath, err)
	}
	return true, nil
}

// ParseHHMM parses a 24-hour "HH:MM" time string.
func ParseHHMM(raw string) (hour, minute int, err error) {
	t, err := time.Parse("15:04", strings.TrimSpace(raw))
	if err != nil {
		return 0, 0, fmt.Errorf("must be in HH:MM (24-hour) format, got %q", raw)
	}
	return t.Hour(), t.Minute(), nil
}

// LoadJSON reads config from a JSON file, applying portable defaults relative to baseDir.
func LoadJSON(path, baseDir string) (Config, error) {
	cfg := Default(baseDir)
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode %s: %w", path, err)
	}
	cfg.TokenFile = ResolvePath(baseDir, cfg.TokenFile)
	cfg.StateFile = ResolvePath(baseDir, cfg.StateFile)
	cfg.HistoryFile = ResolvePath(baseDir, cfg.HistoryFile)
	cfg.LogLocation = ResolvePath(baseDir, cfg.LogLocation)
	cfg.ResolveTimesheetPaths(baseDir)
	if err := cfg.Validate(false); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// SaveJSON validates and atomically writes Config to a JSON file.
func SaveJSON(path string, cfg Config) error {
	if err := cfg.Validate(false); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("create config dir: %w", err)
		}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}

// Load reads an optional .env file and validates required environment variables.
func Load(envPath string) (Config, error) {
	if envPath != "" {
		if err := loadDotEnv(envPath); err != nil {
			return Config{}, err
		}
	}

	baseDir := ResolveBaseDir()
	cfg := Default(baseDir)
	cfg.Name = strings.TrimSpace(os.Getenv("USER_NAME"))
	cfg.EmailID = strings.TrimSpace(os.Getenv("USER_EMAIL"))
	cfg.ClientID = strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID"))
	cfg.ClientSecret = strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET"))
	cfg.SpaceID = strings.TrimSpace(os.Getenv("GOOGLE_CHAT_SPACE_ID"))
	cfg.WebhookURL = strings.TrimSpace(os.Getenv("GOOGLE_CHAT_WEBHOOK_URL"))

	if v := strings.TrimSpace(os.Getenv("TOKEN_FILE")); v != "" {
		cfg.TokenFile = ResolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("STATE_FILE")); v != "" {
		cfg.StateFile = ResolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("STATUS_HISTORY_FILE")); v != "" {
		cfg.HistoryFile = ResolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("LOG_LOCATION")); v != "" {
		cfg.LogLocation = ResolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_TIMEZONE")); v != "" {
		cfg.Timezone = v
	}
	if v := strings.TrimSpace(os.Getenv("MORNING_STATUS_TIME")); v != "" {
		cfg.MorningTime = v
	}
	if v := strings.TrimSpace(os.Getenv("NOON_STATUS_TIME")); v != "" {
		cfg.NoonTime = v
	}
	if v := strings.TrimSpace(os.Getenv("EOD_STATUS_TIME")); v != "" {
		cfg.EODTime = v
	}
	if v := strings.TrimSpace(os.Getenv("TASK_DEFAULT_PRIORITY")); v != "" {
		cfg.DefaultPriority = v
	}
	if v := strings.TrimSpace(os.Getenv("HRMS_URL")); v != "" {
		cfg.HRMSURL = v
	}
	if v := strings.TrimSpace(os.Getenv("HRMS_EMAIL")); v != "" {
		cfg.HRMSEmail = v
	}
	if v := strings.TrimSpace(os.Getenv("HRMS_TIMESHEET_URL")); v != "" {
		cfg.HRMSTimesheetURL = v
	}
	if v := strings.TrimSpace(os.Getenv("CHROME_PATH")); v != "" {
		cfg.ChromePath = v
	}
	if v := strings.TrimSpace(os.Getenv("TIMESHEET_DIR")); v != "" {
		cfg.TimesheetDir = ResolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("HRMS_PROFILE_DIR")); v != "" {
		cfg.HRMSProfileDir = ResolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("TIMESHEET_ENABLED")); v != "" {
		cfg.TimesheetEnabled = !strings.EqualFold(v, "false") && v != "0"
	}
	if rawPoll := strings.TrimSpace(os.Getenv("POLL_INTERVAL_SECONDS")); rawPoll != "" {
		parsed, err := strconv.Atoi(rawPoll)
		if err != nil {
			return Config{}, fmt.Errorf("POLL_INTERVAL_SECONDS must be an integer: %w", err)
		}
		cfg.PollIntervalSec = parsed
	}

	if err := cfg.Validate(true); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, maxEnvLineBytes), maxEnvLineBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\uFEFF"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if key != "" && os.Getenv(key) == "" {
			if err := os.Setenv(key, val); err != nil {
				return fmt.Errorf("set env %s: %w", key, err)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("scan %s: %w", path, err)
	}
	return nil
}
