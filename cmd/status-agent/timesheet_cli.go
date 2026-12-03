package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"algo-daily-status/internal/chat"
	"algo-daily-status/internal/config"
	"algo-daily-status/internal/oauth"
	"algo-daily-status/internal/timesheet"
	"algo-daily-status/internal/ui"
)

// runTimesheetCLI runs one timesheet command from the command line and returns the
// process exit code. It reads the same config as the agent.
//
//	status-agent --timesheet preview --month 2026-11
//	status-agent --timesheet fill    --month 2026-11 [--dates 2026-11-02,2026-11-03] [--overwrite] [--dry-run]
//	status-agent --timesheet read    --month 2026-11
//	status-agent --timesheet open | inspect
//	status-agent --timesheet render  --month 2026-11
func runTimesheetCLI(ctx context.Context, cfg config.Config, logger *slog.Logger, cmd, month, dates string, overwrite, dryRun bool) int {
	if err := cfg.Validate(false); err != nil {
		fmt.Println("ERROR: invalid configuration:", err)
		return 1
	}
	ym := timesheet.MonthOf(time.Now().In(cfg.Location))
	if month != "" {
		parsed, err := timesheet.ParseYearMonth(month)
		if err != nil {
			fmt.Println("ERROR:", err)
			return 1
		}
		ym = parsed
	}
	var dateList []string
	for _, d := range strings.Split(dates, ",") {
		if d = strings.TrimSpace(d); d != "" {
			dateList = append(dateList, d)
		}
	}
	notify := func(s string) { fmt.Println(s) }

	switch cmd {
	case "open", "inspect", "read":
		driver, err := ui.BuildHRMSDriver(cfg, logger)
		if err != nil {
			fmt.Println("ERROR:", err)
			return 1
		}
		switch cmd {
		case "open":
			u, err := driver.Open(ctx, notify)
			if err != nil {
				fmt.Println("ERROR:", err)
				return 1
			}
			fmt.Println("Ready:", u)
		case "inspect":
			out, err := driver.Inspect(ctx, notify)
			if err != nil {
				fmt.Println("ERROR:", err)
				return 1
			}
			fmt.Println(out)
		case "read":
			rows, err := driver.Read(ctx, ym, notify)
			if err != nil {
				fmt.Println("ERROR:", err)
				return 1
			}
			for _, r := range rows {
				date := r.Date
				if date == "" {
					date = "??/??/????"
				}
				locked := ""
				if r.Locked {
					locked = " [locked]"
				}
				val := strings.ReplaceAll(strings.TrimSpace(r.Value), "\n", " | ")
				if val == "" {
					val = "(empty)"
				}
				fmt.Printf("%s%s: %s\n", date, locked, val)
			}
		}
		return 0

	case "render":
		store := timesheet.Store{Dir: cfg.TimesheetDir}
		mf, err := store.Load(ym)
		if err == nil {
			err = store.Save(ym, mf, time.Now().In(cfg.Location))
		}
		if err != nil {
			fmt.Println("ERROR:", err)
			return 1
		}
		fmt.Println("Wrote", store.MonthDir(ym))
		return 0

	case "fill", "preview":
		var source timesheet.MessageSource
		if cfg.ClientID != "" && cfg.ClientSecret != "" && cfg.SpaceID != "" {
			if oc, err := oauth.NewClient(cfg.ClientID, cfg.ClientSecret, cfg.TokenFile); err == nil {
				if cc, err := chat.NewGoogleChatClient(oc); err == nil {
					source = cc
				}
			}
		}
		svc, err := ui.BuildTimesheetService(cfg, source, logger)
		if err != nil {
			fmt.Println("ERROR:", err)
			return 1
		}
		req := timesheet.Request{Month: ym, Preview: cmd == "preview", DryRun: dryRun, Dates: dateList}
		if overwrite {
			req.Overwrite = dateList
		}
		out := svc.Run(ctx, req, notify)
		for _, m := range out.Messages {
			fmt.Println(m)
			fmt.Println()
		}
		return 0
	}
	fmt.Println("Usage: status-agent --timesheet <fill|preview|read|open|inspect|render> [--month YYYY-MM] [--dates YYYY-MM-DD,...] [--overwrite] [--dry-run]")
	return 1
}
