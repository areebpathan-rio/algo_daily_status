package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"algo-daily-status/internal/config"
	"algo-daily-status/internal/oauth"
	"algo-daily-status/internal/ui"
)

func main() {
	workerMode := flag.Bool("worker", false, "Run headless status agent worker")
	authOnly := flag.Bool("auth", false, "Run interactive OAuth 2.0 browser sign-in and save token")
	configPathFlag := flag.String("config", "", "Path to config.json")
	envFile := flag.String("env", ".env", "Path to optional .env configuration file")
	startAt := flag.String("start-at", "", "Optional simulated local start time (HH:MM) for testing")
	stateOverride := flag.String("state", "", "Optional state file path override")
	tsCmd := flag.String("timesheet", "", "Run a timesheet command and exit: fill | preview | read | open | inspect | render")
	tsMonth := flag.String("month", "", "Timesheet month as YYYY-MM (default: current month)")
	tsDates := flag.String("dates", "", "Timesheet: only these dates, comma-separated YYYY-MM-DD")
	tsOverwrite := flag.Bool("overwrite", false, "Timesheet fill: replace existing HRMS text on the --dates days")
	tsDryRun := flag.Bool("dry-run", false, "Timesheet fill: report what would be filled without typing")
	flag.Parse()

	baseDir := config.ResolveBaseDir()
	configPath := *configPathFlag
	if configPath == "" {
		configPath = filepath.Join(baseDir, "config.json")
	}

	cfg, err := loadRuntimeConfig(baseDir, configPath, *envFile)
	if err != nil {
		cfg = config.Default(baseDir)
	}
	if *stateOverride != "" {
		cfg.StateFile = config.ResolvePath(baseDir, *stateOverride)
	}

	logger, closeLog := initLogger(cfg.LogLocation)
	defer closeLog()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *authOnly {
		if err := cfg.Validate(true); err != nil {
			logger.Error("invalid configuration", "err", err)
			os.Exit(1)
		}
		oauthClient, err := oauth.NewClient(cfg.ClientID, cfg.ClientSecret, cfg.TokenFile)
		if err != nil {
			logger.Error("initialize oauth client", "err", err)
			os.Exit(1)
		}
		authCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		err = oauthClient.AuthorizeInteractive(authCtx, func(authURL string) {
			fmt.Printf("Open this URL in your browser to authorize:\n\n%s\n\nWaiting for callback...\n", authURL)
		})
		if err != nil {
			logger.Error("oauth authorization failed", "err", err)
			os.Exit(1)
		}
		logger.Info("oauth authorization succeeded", "token_file", cfg.TokenFile)
		return
	}

	if *tsCmd != "" {
		os.Exit(runTimesheetCLI(ctx, cfg, logger, *tsCmd, *tsMonth, *tsDates, *tsOverwrite, *tsDryRun))
	}

	if *workerMode || *startAt != "" {
		releaseLock, lockErr := ui.AcquireWorkerLock()
		if lockErr != nil {
			logger.Warn("worker lock held; exiting duplicate instance", "err", lockErr)
			return
		}
		defer releaseLock()

		if err := cfg.Validate(true); err != nil {
			logger.Error("invalid configuration", "err", err)
			os.Exit(1)
		}
		sched, err := ui.BuildScheduler(cfg, logger)
		if err != nil {
			logger.Error("initialize scheduler", "err", err)
			os.Exit(1)
		}

		var timeOffset time.Duration
		if *startAt != "" {
			parsedTOD, err := time.ParseInLocation("15:04", *startAt, cfg.Location)
			if err != nil {
				logger.Error("invalid -start-at format (expected HH:MM)", "err", err)
				os.Exit(1)
			}
			realNow := time.Now().In(cfg.Location)
			simStart := time.Date(realNow.Year(), realNow.Month(), realNow.Day(), parsedTOD.Hour(), parsedTOD.Minute(), 0, 0, cfg.Location)
			timeOffset = simStart.Sub(realNow)
			sched.SetLastProcessedTime(realNow)
			logger.Info("simulated clock enabled", "simulated_start", simStart.Format(time.RFC3339))
		}

		logger.Info("status agent worker started", "user", cfg.Name, "space", cfg.SpaceID, "timezone", cfg.Location.String(), "poll_interval", cfg.PollInterval.String(), "morning", cfg.MorningTime, "noon", cfg.NoonTime, "eod", cfg.EODTime, "default_priority", cfg.DefaultPriority, "timesheet", cfg.TimesheetEnabled)
		ui.RunLoopAt(ctx, sched, cfg.PollInterval, timeOffset, logger)
		logger.Info("status agent worker shutting down")
		return
	}

	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
	}
	srv := ui.NewServer(baseDir, configPath, exePath, cfg, logger)
	if err := srv.Run(ctx); err != nil {
		logger.Error("configuration UI failed", "err", err)
		os.Exit(1)
	}
}

func loadRuntimeConfig(baseDir, configPath, envFile string) (config.Config, error) {
	cfg, err := config.LoadJSON(configPath, baseDir)
	if err == nil {
		return cfg, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return config.Config{}, err
	}
	return config.Load(config.ResolvePath(baseDir, envFile))
}

func initLogger(logDir string) (*slog.Logger, func()) {
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})), func() {}
	}
	logPath := filepath.Join(logDir, "status-agent.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})), func() {}
	}
	mw := io.MultiWriter(os.Stdout, f)
	return slog.New(slog.NewTextHandler(mw, &slog.HandlerOptions{Level: slog.LevelInfo})), func() {
		_ = f.Close()
	}
}
