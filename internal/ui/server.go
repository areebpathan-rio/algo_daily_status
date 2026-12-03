package ui

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"algo-daily-status/internal/agent"
	"algo-daily-status/internal/chat"
	"algo-daily-status/internal/config"
	"algo-daily-status/internal/hrms"
	"algo-daily-status/internal/oauth"
	"algo-daily-status/internal/status"
	"algo-daily-status/internal/timesheet"
)

//go:embed index.html
var indexHTML []byte

const (
	maxJSONBodyBytes = 1 << 20
	uiHeartbeatTTL   = 15 * time.Second
)

// Server serves the portable configuration and control UI.
type Server struct {
	baseDir    string
	configPath string
	pidPath    string
	exePath    string
	logger     *slog.Logger

	mu            sync.Mutex
	cfg           config.Config
	fgCancel      context.CancelFunc
	lastHeartbeat time.Time
}

// NewServer initializes the configuration UI server.
func NewServer(baseDir, configPath, exePath string, cfg config.Config, logger *slog.Logger) *Server {
	return &Server{
		baseDir:       baseDir,
		configPath:    configPath,
		pidPath:       filepath.Join(baseDir, "agent.pid"),
		exePath:       exePath,
		cfg:           cfg,
		logger:        logger,
		lastHeartbeat: time.Now(),
	}
}

// Run starts the local HTTP UI server, opens the browser, and blocks until ctx is cancelled or UI closes.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen UI server: %w", err)
	}
	defer ln.Close()

	uiURL := fmt.Sprintf("http://%s", ln.Addr().String())
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/agent/start", s.handleStart)
	mux.HandleFunc("/api/agent/stop", s.handleStop)
	mux.HandleFunc("/api/oauth/start", s.handleOAuthStart)
	mux.HandleFunc("/api/heartbeat", s.handleHeartbeat)
	mux.HandleFunc("/api/ui-closed", s.handleUIClosed)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	uiCtx, cancelUI := context.WithCancel(ctx)
	defer cancelUI()

	go s.watchForegroundHeartbeat(uiCtx, cancelUI)
	go func() {
		<-uiCtx.Done()
		s.stopForeground()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	s.logger.Info("configuration UI started", "url", uiURL)
	openBrowser(uiURL)

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(indexHTML)
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		cfg := s.cfg
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, cfg)
	case http.MethodPost:
		var incoming config.Config
		dec := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes))
		if err := dec.Decode(&incoming); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
			return
		}
		incoming.StateFile = config.ResolvePath(s.baseDir, defaultOr(incoming.StateFile, "state.json"))
		incoming.HistoryFile = config.ResolvePath(s.baseDir, defaultOr(incoming.HistoryFile, "ALGO_Daily_Status_History.md"))
		incoming.TokenFile = config.ResolvePath(s.baseDir, defaultOr(incoming.TokenFile, "token.json"))
		incoming.LogLocation = config.ResolvePath(s.baseDir, defaultOr(incoming.LogLocation, "logs"))
		incoming.ResolveTimesheetPaths(s.baseDir)
		if err := incoming.Validate(true); err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		if err := config.SaveJSON(s.configPath, incoming); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		s.mu.Lock()
		s.cfg = incoming
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, incoming)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	cfg := s.cfg
	fgRunning := s.fgCancel != nil
	s.mu.Unlock()

	bgPID := s.readAliveWorkerPID()
	running := fgRunning || bgPID > 0
	mode := "stopped"
	if bgPID > 0 {
		mode = "background"
	} else if fgRunning {
		mode = "foreground"
	}

	_, tokErr := os.Stat(cfg.TokenFile)
	logs := readLogTail(filepath.Join(cfg.LogLocation, "status-agent.log"), 8192)

	writeJSON(w, http.StatusOK, map[string]any{
		"running":     running,
		"mode":        mode,
		"pid":         bgPID,
		"token_ready": tokErr == nil,
		"logs":        logs,
	})
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()

	if err := cfg.Validate(true); err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}

	if cfg.BackgroundRun {
		s.stopForeground()
		if pid := s.readAliveWorkerPID(); pid > 0 {
			_ = killProcess(pid)
			_ = os.Remove(s.pidPath)
		}
		pid, err := spawnDetachedWorker(s.exePath, s.configPath)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		_ = os.WriteFile(s.pidPath, []byte(strconv.Itoa(pid)), 0600)
		writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Background agent started (PID %d). It will keep running if you close this window.", pid), "pid": pid})
		return
	}

	// Foreground mode: stop any background worker and run in-process tied to UI session.
	if pid := s.readAliveWorkerPID(); pid > 0 {
		_ = killProcess(pid)
		_ = os.Remove(s.pidPath)
	}
	if err := s.startForeground(cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Agent started in UI session (will stop when UI closes)."})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.stopForeground()
	if pid := s.readAliveWorkerPID(); pid > 0 {
		if err := killProcess(pid); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		_ = os.Remove(s.pidPath)
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Agent stopped."})
}

func (s *Server) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()

	oauthClient, err := oauth.NewClient(cfg.ClientID, cfg.ClientSecret, cfg.TokenFile)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	urlCh := make(chan string, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if err := oauthClient.AuthorizeInteractive(ctx, func(authURL string) {
			urlCh <- authURL
		}); err != nil {
			s.logger.Error("oauth authorization failed", "err", err)
		}
	}()

	select {
	case authURL := <-urlCh:
		writeJSON(w, http.StatusOK, map[string]string{"auth_url": authURL})
	case <-time.After(5 * time.Second):
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "timed out starting OAuth listener"})
	}
}

func (s *Server) handleHeartbeat(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.lastHeartbeat = time.Now()
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUIClosed(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	bg := s.cfg.BackgroundRun
	s.mu.Unlock()
	if !bg {
		s.stopForeground()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) watchForegroundHeartbeat(ctx context.Context, cancelUI context.CancelFunc) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			bg := s.cfg.BackgroundRun
			fgActive := s.fgCancel != nil
			stale := time.Since(s.lastHeartbeat) > uiHeartbeatTTL
			s.mu.Unlock()
			if !bg && fgActive && stale {
				s.logger.Info("UI closed; stopping foreground agent")
				s.stopForeground()
				cancelUI()
				return
			}
		}
	}
}

func (s *Server) startForeground(cfg config.Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fgCancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	sched, err := BuildScheduler(cfg, s.logger)
	if err != nil {
		cancel()
		return err
	}
	s.fgCancel = cancel
	go RunLoop(ctx, sched, cfg.PollInterval, s.logger)
	return nil
}

func (s *Server) stopForeground() {
	s.mu.Lock()
	cancel := s.fgCancel
	s.fgCancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Server) readAliveWorkerPID() int {
	data, err := os.ReadFile(s.pidPath)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || !isProcessAlive(pid) {
		_ = os.Remove(s.pidPath)
		return 0
	}
	return pid
}

// BuildScheduler wires OAuth, Google Chat, and Scheduler options from Config.
func BuildScheduler(cfg config.Config, logger *slog.Logger) (*agent.Scheduler, error) {
	oauthClient, err := oauth.NewClient(cfg.ClientID, cfg.ClientSecret, cfg.TokenFile)
	if err != nil {
		return nil, fmt.Errorf("init oauth: %w", err)
	}
	chatClient, err := chat.NewGoogleChatClient(oauthClient)
	if err != nil {
		return nil, fmt.Errorf("init chat client: %w", err)
	}
	if cfg.WebhookURL != "" {
		chatClient.SetWebhookURL(cfg.WebhookURL)
	}
	if moved, err := config.MigrateLegacyHistory(cfg.HistoryFile); err != nil {
		logger.Warn("could not migrate legacy history file", "err", err)
	} else if moved {
		logger.Info("renamed legacy IFB history file", "history_file", cfg.HistoryFile)
	}
	sched, err := agent.NewScheduler(chatClient, cfg.SpaceID, cfg.StateFile, cfg.HistoryFile, cfg.Location, logger)
	if err != nil {
		return nil, fmt.Errorf("init scheduler: %w", err)
	}
	sched.SetStatusLogDir(cfg.StatusLogDir)
	if cfg.TimesheetEnabled {
		svc, err := BuildTimesheetService(cfg, chatClient, logger)
		if err != nil {
			return nil, fmt.Errorf("init timesheet: %w", err)
		}
		sched.SetTimesheet(svc)
	}
	mh, mm, _ := config.ParseHHMM(cfg.MorningTime)
	nh, nm, _ := config.ParseHHMM(cfg.NoonTime)
	eh, em, _ := config.ParseHHMM(cfg.EODTime)
	sched.SetOptions(agent.Options{
		MorningHour:        mh,
		MorningMinute:      mm,
		BODWindowMinutes:   30,
		SnoozeStep:         time.Duration(cfg.SnoozeMinutes) * time.Minute,
		NoonHour:           nh,
		NoonMinute:         nm,
		EODHour:            eh,
		EODMinute:          em,
		FallbackTimeout:    time.Duration(cfg.FallbackMinutes) * time.Minute,
		DefaultPriority:    status.Priority(cfg.DefaultPriority),
		GrammarCheck:       cfg.GrammarCheck,
		RephraseCheck:      cfg.RephraseCheck,
		AskNextDaySchedule: cfg.AskNextDaySchedule,
	})
	return sched, nil
}

// BuildTimesheetService wires the collector, the activity store and the HRMS driver.
// chatClient may be nil (no Google Chat source).
func BuildTimesheetService(cfg config.Config, chatClient timesheet.MessageSource, logger *slog.Logger) (*timesheet.Service, error) {
	driver, err := BuildHRMSDriver(cfg, logger)
	if err != nil {
		return nil, err
	}
	return &timesheet.Service{
		Collector: &timesheet.Collector{
			StatusLogDir: cfg.StatusLogDir,
			HistoryFile:  cfg.HistoryFile,
			Chat:         chatClient,
			SpaceID:      cfg.SpaceID,
			Loc:          cfg.Location,
			IsAgentText:  agent.IsAgentText,
		},
		Store:  timesheet.Store{Dir: cfg.TimesheetDir},
		Filler: driver,
		Loc:    cfg.Location,
	}, nil
}

// BuildHRMSDriver returns the Chrome driver for the HRMS timesheet.
func BuildHRMSDriver(cfg config.Config, logger *slog.Logger) (*hrms.Driver, error) {
	return hrms.New(hrms.Config{
		HRMSURL:      cfg.HRMSURL,
		Email:        cfg.EffectiveHRMSEmail(),
		TimesheetURL: cfg.HRMSTimesheetURL,
		URLFile:      filepath.Join(cfg.TimesheetDir, "hrms.local.json"),
		ChromePath:   cfg.ChromePath,
		ProfileDir:   cfg.HRMSProfileDir,
		DebugPort:    cfg.HRMSDebugPort,
		LoginTimeout: time.Duration(cfg.HRMSLoginTimeoutSec) * time.Second,
		SaveDelay:    time.Duration(cfg.HRMSSaveDelayMS) * time.Millisecond,
		DebugDir:     filepath.Join(filepath.Dir(cfg.HRMSProfileDir), "hrms-debug"),
		Logger:       logger,
	})
}

// RunLoop executes initial and periodic scheduler ticks until ctx is cancelled.
func RunLoop(ctx context.Context, sched *agent.Scheduler, pollInterval time.Duration, logger *slog.Logger) {
	RunLoopAt(ctx, sched, pollInterval, 0, logger)
}

// RunLoopAt is RunLoop with a clock offset, used by --start-at to simulate a time of day.
func RunLoopAt(ctx context.Context, sched *agent.Scheduler, pollInterval, offset time.Duration, logger *slog.Logger) {
	sched.SetJobParent(ctx)
	if err := sched.Tick(ctx, time.Now().Add(offset)); err != nil {
		logger.Error("initial tick failed", "err", err)
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			logger.Info("status agent stopped")
			return
		case now := <-ticker.C:
			tickCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
			if err := sched.Tick(tickCtx, now.Add(offset)); err != nil {
				logger.Error("tick failed", "err", err)
			}
			cancel()
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func defaultOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func readLogTail(path string, maxBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := int64(0)
	if info.Size() > maxBytes {
		start = info.Size() - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	return string(data)
}
