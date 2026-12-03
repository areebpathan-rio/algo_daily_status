# ALGO Daily Status Agent — Implemented Logic

This document lists every rule and workflow implemented in the Go status agent (this repository).

---

## 1. Configuration & Startup (`internal/config/config.go`, `cmd/status-agent/main.go`)
- **Environment Loading**: Reads `.env` (stripping any UTF-8 BOM) and environment variables without overriding already-set OS variables.
- **Fail-Fast Validation**: Requires `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, and `GOOGLE_CHAT_SPACE_ID` (must start with `spaces/`), and enforces `POLL_INTERVAL_SECONDS` between `5` and `300` (default `15`).
- **Timezone**: Loads `AGENT_TIMEZONE` (default `Asia/Kolkata`) for all schedule windows and date formatting.
- **CLI Flags**:
  - `--auth`: Runs a one-time local OAuth 2.0 PKCE browser sign-in and saves `token.json`.
  - `--env`: Path to an alternate `.env` file.
  - `--start-at HH:MM`: Optional simulated local start time for testing.
  - `--state`: Optional state file path override.
- **Graceful Shutdown**: Listens for `SIGINT`/`SIGTERM` and shuts down cleanly while preserving `state.json`.

---

## 2. Authentication & Google Chat Transport (`internal/oauth/oauth.go`, `internal/chat/client.go`)
- **OAuth 2.0 Desktop Flow**: Uses PKCE (`S256`) with scopes `chat.messages.readonly` and `chat.messages.create`. Automatically refreshes expired access tokens using the saved `refresh_token` and writes `token.json` atomically (`0600`).
- **Reading Messages (`ListMessages`)**: Polls `GET /v1/{spaceID}/messages` via OAuth ordered by `createTime desc` and returns messages oldest-first.
- **Sending Messages (`SendMessage`)**:
  - If `GOOGLE_CHAT_WEBHOOK_URL` is configured, posts via the incoming webhook so single newlines render tightly without extra blank lines.
  - Otherwise, posts via `POST /v1/{spaceID}/messages` using the OAuth Bearer token.
- **Self-Message & Bot Filtering (`internal/agent/scheduler.go`)**:
  - Ignores messages whose ID is in `sent_message_ids`, whose `sender.type` is `BOT`, or whose text starts with agent prefixes (`BOD | Date:`, `NOON | Date:`, `EOD | Date:`, alerts, or confirmation prompts).

---

## 3. Task Parsing, Grammar & Status Rules (`internal/status/formatter.go`)
- **Single `IP` Rule**: At most one task can be `IP` (In Progress) at any time. Marking a new task `IP` automatically transitions any earlier `IP` task to `DEF`.
- **Flexible `IP` / Status Placement**: Recognizes status tags (`NS`, `IP`, `CMP`, `BLK`, `DEF`, `CAN`) either:
  - In front of a task (`IP - Task`, `IP: Task`, `(IP) Task`, `IP Task`), or
  - At the end of a task (`Task (IP)`, `Task -IP`, `Task – IP`).
- **BOD Task Ordering (`ReorderBODWithIPFirst`)**:
  - Places the task marked `IP` first as `[T1]` (if none is marked `IP`, defaults the first task to `IP`).
  - Numbers all remaining tasks sequentially as `[T2]`, `[T3]`, `[T4]`, etc.
  - At BOD (`existing == nil`), carry-forward `[T1]`/`[T2]` prefixes in the user's message are treated as distinct tasks rather than merging into earlier lines.
- **Description & Outcome Splitting**: Splits `Task – Expected outcome` on ` – ` without repeating the task description. If no separate outcome is given, omits the redundant duplicate.
- **Text & Typo Normalization (`NormalizeTaskText`)**: Capitalizes the first letter, normalizes acronyms (`TM1`, `MSL`, `UI`, `BRD`, `SAP`), fixes common typos (`udpating`, `secanrios`, `listied`, `questionaries`), and rewrites leading `"updated the ..."` to `"Update the ..."`.

---

## 4. Formatting & History Logging (`internal/status/formatter.go`)
- **BOD Format (`FormatBOD`)**:
  - `Planned Work:` lists only the active `IP` task (`[T1]`).
  - `CF (Carry Forward):` lists all non-`IP` tasks (`[T2]`, `[T3]`, ...).
  - Includes `NA (New/Additional Work):`, `BLK (Blockers):`, and `Availability:` (`None` when empty).
- **NOON Format (`FormatNOON`)**:
  - `Against BOD:` lists active/completed BOD tasks (`IP`, `CMP`, `BLK`).
  - `CF (Carry Forward):` lists pending `NS`/`DEF` tasks.
  - Includes `NW (New Work):`, `DEV (Deviations):`, `BLK (Blockers):`, and `RPL (Revised Plan):`.
- **EOD Format (`FormatEOD`)**:
  - `Against BOD:` lists outcomes for BOD tasks.
  - `NW (New Work Completed):` lists tasks added during the day.
  - `CF (Carry Forward):` automatically lists all tasks not marked `CMP` or `CAN`.
  - Includes `BLK (Blockers):` and `Tomorrow's Focus:`.
- **History Persistence (`AppendHistory`)**: Appends every finalized `BOD`, `NOON`, and `EOD` block under `## DD-MMM-YYYY` in `ALGO_Daily_Status_History.md`.

---

## 5. Daily Schedule, Fallbacks & Confirmations (`internal/agent/scheduler.go`)
- **Day Rollover (`rolloverDay`)**:
  - Resets daily flags on date change, carries over `NextDayPaused` into `PausedToday`, and saves any non-`CMP`/`CAN` tasks from the previous day into `CarryForward`.
  - Tracks whether yesterday's working-day prompt went unanswered.
- **09:30 AM Working-Day Follow-up**: If the previous evening's working-day question was not answered, asks again at `09:30 AM` before BOD.
- **BOD Window (10:00 AM – 10:30 AM)**:
  - Sends reminders at `10:00`, `10:10`, `10:20`, and `10:30 AM` until you reply with task pointers.
  - Each reminder includes the previous day's `Carry Forward` items (from `state.json` or `ALGO_Daily_Status_History.md`).
  - Stops reminders immediately once pointers are received and posts + logs the BOD status.
- **Pre-Post Open Task Completion Check**:
  - Before posting **NOON** or **EOD** from new pointers, if a previously open `IP` task was not explicitly given a final status in the new pointers, the agent asks:
    `Before I post your <SLOT> status: is your previously open task [<ID>] (<desc>) completed? Please reply Yes (CMP) or No (DEF/paused).`
  - Sets that task to `CMP` on `Yes`/`CMP`, or `DEF` on `No`/`DEF` (or after a 5-minute timeout), then posts and logs the status.
- **NOON Window (1:00 PM)**:
  - Any pointers posted between BOD and `1:00 PM` are buffered and compiled automatically at `1:00 PM` with no alert.
  - If no pointers were posted by `1:00 PM`, sends a Noon alert.
  - If no reply arrives within 5 minutes (`1:05 PM`), adapts the BOD status into `NOON` format and posts + logs it.
- **EOD Window (6:30 PM)**:
  - Any pointers posted between NOON and `6:30 PM` are buffered and compiled automatically at `6:30 PM`.
  - If no pointers were posted by `6:30 PM`, sends an EOD alert.
  - If no reply arrives within 5 minutes (`6:35 PM`), carries forward the NOON status into `EOD` format and posts + logs it.
- **Next Working Day Confirmation (Post-EOD)**:
  - After EOD is finalized, asks whether tomorrow is a working day.
  - `Yes`: Keeps tomorrow's schedule active.
  - `No`: Sets `NextDayPaused = true` so tomorrow's BOD/NOON/EOD alerts are skipped, and checks in again after `6:30 PM` on the paused day.
  - No reply: Re-asks at `09:30 AM` the next morning.

---

## 6. HRMS Timesheet Fill (`internal/timesheet`, `internal/hrms`, `internal/agent/timesheet.go`)
Full design: `docs/specs/timesheet-integration.md`.
- **Chat Commands** (handled before working-day, paused-day and BOD/NOON/EOD handling, so they are never read as task pointers):
  - `fill timesheet for november` (also `nov 2026`, `2026-11`, `last month`, or no month for the current one): collects, summarizes, saves and fills HRMS straight away.
  - Add the word `preview` anywhere in a fill command to get the lines first; the agent fills only after `Yes` (or `yes fill`). `No` / `cancel timesheet` cancels. A preview expires after 60 minutes.
  - `... overwrite 07-Nov,12-Nov` allows replacing text that is already in those HRMS boxes.
  - `timesheet 10-Nov: Worked on X; Fixed Y` sets a day by hand; `timesheet 10-Nov: Leave` marks it as leave. Manual days are never regenerated.
  - `timesheet status` reports the running or last run; `cancel timesheet` also stops a running fill.
  - A plain `Yes`/`No` answers whichever question (working day, open task, timesheet preview) was asked last.
- **Sources** (per day, first match wins): manual entries → `status-log/YYYY-MM.jsonl` (written on every BOD/NOON/EOD from now on) → `ALGO_Daily_Status_History.md` → Google Chat messages of the command sender in the agent's Space.
- **Rule-based Summary**: latest slot per task wins (EOD > NOON > BOD); `CMP` and untagged work become past-tense lines, `IP` becomes "Worked on …" (plus any done part of its update), `BLK`/`DEF` count only for work they report, plans/CF/blockers/RPL are dropped; duplicates removed; at most 5 lines per day.
- **Storage**: `timesheets/<YYYY>/<MM>-<Month>/activities.json` and `activities.md`, the same format as timesheet-sync.
- **HRMS Fill**: a Go port of timesheet-sync's `hrms.mjs` using chromedp. It opens (or reuses) a dedicated Chrome profile on the debug port, submits the HRMS email login once, waits for any Google sign-in (posting a chat message asking you to sign in), switches to the month, types only into empty Activities boxes, reloads to confirm each save, and reports `FILLED / ALREADY / HAS_OTHER_TEXT / NO_ROW / LOCKED / NOT_SAVED`. It never submits the timesheet, never touches client/project/in-out times, and never handles a password.
- **Background Job**: the fill runs in a goroutine; progress and results reach the chat through the scheduler's next tick, so status polling never blocks. A run interrupted by a restart is reported.
