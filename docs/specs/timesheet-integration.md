# HRMS Timesheet Fill from Google Chat (timesheet-sync integration)

Status: Implemented
Owner: Rushikesh Belkunde

## Purpose
Let the user type a command such as `fill timesheet for november` in their Google Chat Space. The ALGO status agent then:
1. collects that user's BOD / NOON / EOD statuses for the month,
2. turns each day into short "Activities Performed" lines (rule-based, no AI),
3. fills those lines into the Algorisys HRMS monthly timesheet,
4. replies in the Space with the result.

This brings the `timesheet-sync` project (`../timesheet-sync`: the `/timesheet` skill plus `scripts/hrms.mjs`) into the Go agent, so it runs from chat with no editor, no Node.js and no AI key.

## Decisions taken
| Topic | Decision | Why |
|---|---|---|
| Summarizer | Rule-based Go code. No LLM, no API key. | Works offline for every user. The agent already holds the statuses as structured tasks (status, description, outcome), so rules work better here than on pasted chat text. |
| HRMS driver | Port `scripts/hrms.mjs` to Go with `chromedp`. Its page JavaScript (`tagRows`, `ensureMonth`) is reused word for word. | `status-agent.exe` stays a single file. Users need only Chrome, not Node.js and `npm install`. |
| Who "that user" is | The sender of the command message (its `sender.name`, `users/...`). | One agent install serves one person, as in the existing spec. In a shared project Space this still keeps only that person's messages. |
| Source Space | The agent's own Space (`space_chat_id`) only, for now. | That is where the agent posts statuses and where the command is typed. Other Spaces can be added later (see Risks). |
| Confirmation | The command fills straight away. If it contains the word `preview`, the agent posts the lines first and fills only after the user replies Yes. | Quick by default, with a check step on request. |
| File formats | Same `timesheets/<YYYY>/<MM>-<Month>/activities.json` schema as timesheet-sync. | Either tool can read or fill the other's data during the changeover. |

## Scope
In:
- Chat commands to fill (straight away, or after a preview and a Yes), overwrite, and give activities by hand for days with no status (grammar below).
- Collecting a month of statuses from (a) a new structured status log, (b) `ALGO_Daily_Status_History.md`, and (c) the Google Chat API on the agent's Space (`space_chat_id`) for days the first two don't cover.
- Rule-based activity lines, following the Keep / Drop / Style rules of the timesheet-sync skill.
- A Go port of `hrms.mjs`: Chrome over DevTools with a dedicated profile, email login, the same checks after saving, and the same result codes.
- Long-running fills in a background job, so status polling keeps working.
- A new "HRMS Timesheet" section in the config UI, plus a `--timesheet` CLI for manual runs.

Out:
- Pressing "Submit Timesheet for Approval" in HRMS. That stays a manual step.
- Typing, asking for or storing any password. Google sign-in stays manual in the Chrome window.
- Touching client, project, in-time or out-time. HRMS fills those itself.
- Several users on one agent install.
- Any LLM or AI summarization.

## Chat commands
Matching ignores case. A month name without a year means the most recent such month that is not in the future (on 02-Dec-2026, `november` means 2026-11 and `january` means 2026-01). With no month given, the current month is used.

| Command | Action |
|---|---|
| `fill timesheet for november` / `fill timesheet nov 2026` / `fill timesheet 2026-11` / `fill timesheet last month` | Summarize, save, fill HRMS, then report. |
| `fill timesheet for november preview` / `preview fill timesheet for november` | The word `preview` anywhere in a fill command. Summarize, save, and post the lines, then ask "Reply Yes to fill HRMS, or No to cancel". HRMS is not touched until the user replies Yes. |
| `yes` / `yes fill` (while a preview is waiting) | Fill HRMS with the previewed lines, then report. |
| `no` / `cancel timesheet` (while a preview is waiting) | Drop the pending fill. The saved activities.json stays, so a later fill reuses it. |
| `fill timesheet for november overwrite 07-Nov,12-Nov` | Fill as above, and also replace the existing text on those days. |
| `timesheet 10-Nov: Worked on X; Fixed Y` | Set that day's activities by hand (`;` separates lines). They are never auto-replaced. Fill again to push them. |
| `timesheet 10-Nov: Leave` | Record the day as handled with no activities, and stop listing it as a gap. |
| `timesheet status` | Repost the last job's result, or say that a job is still running. |

Every agent reply starts with `Timesheet |`. That prefix is added to `isAgentText`, so the agent never reads its own replies as task pointers or as source material.

## End-to-end flow
```
User in Space: "fill timesheet for november"
  │
  ▼ Scheduler.processIncoming (runs before working-day, paused-day and BOD/NOON/EOD handling)
  │   timesheet.ParseCommand(text) → {Action: Fill, Month: 2026-11, Overwrite: [], SenderID: users/123}
  │   job already running? → reply "Timesheet | already running for <month>"
  │   otherwise start the background job, and reply "Timesheet | Working on November 2026…"
  │   (with "preview": the job stops after step 3, posts the lines + "Reply Yes to fill HRMS, or No to cancel",
  │    and the Scheduler records timesheet_pending; a later "yes" starts the job again at step 4)
  ▼
timesheet.Job (goroutine, with its own context; not limited by the 25 s Tick timeout)
  1. Collect   statuslog JSONL ▸ history .md ▸ Chat API (month range, that sender only)
  2. Summarize per day → []string activity lines
  3. Save      activities.json (merge rules) + activities.md
  4. Fill      hrms.Fill(month, dates, overwrite) via chromedp
               └─ login needed → post "Please sign in to HRMS in the Chrome window on your PC (waiting 5 min)"
  5. Report    results channel
  ▼
Scheduler.Tick drains the results channel → sendAndTrack(...)  (all state changes stay on the Tick goroutine)
```

## Data sources (in priority order per day)
1. Manual entries from `timesheet DD-Mon: ...` (`"source": "manual"` in activities.json).
2. Structured status log (new): `status-log/YYYY-MM.jsonl`. `publishBOD`, `publishNOON`, `publishEOD` and both fallback paths append `{"date","slot","tasks":[status.Task...]}` to it. These are exact statuses with no text parsing. Recording starts in Phase 1, so it covers December 2026 onward.
3. History file `ALGO_Daily_Status_History.md`: split on `## DD-Mon-YYYY` and `### BOD|NOON|EOD`, then parse each `[Tn] – …` line. A line counts as a status when it is exactly one of `NS IP CMP BLK DEF CAN`, which covers both line layouts the formatter writes (`[ID] – STATUS – outcome` in EOD and NW, `[ID] – text – STATUS – PRIO` in NOON). This is the main source for November.
4. Google Chat API, reading only the agent's Space (`space_chat_id`), for days still missing (for example, statuses typed by hand before the agent was installed, or free-form `Status:` / `=>` bullets). It keeps messages whose sender is the command sender, plus BOT messages that start with `BOD|NOON|EOD | Date:` when a webhook posts the agent's statuses. A formatted status (`EOD | Date: …`) counts for the date written in it; if that differs from the day it was posted, the reply mentions it. Other messages count for the day of their `createTime` in the agent's time zone. Free-text lines (raw pointers, `=>` bullets) are used only for days with no formatted status in the Space.

Needed changes in `internal/chat`: add `ListMessagesRange(ctx, spaceID, from, to)`, which uses `filter=createTime > "…" AND createTime < "…"` and follows `pageToken` pages (page size up to 1000). The existing `chat.messages.readonly` scope already covers this, so no new OAuth consent is needed.

## Rule-based summarizer (`internal/timesheet/summarize.go`)
This turns the `/timesheet` skill's prose rules into code.

Picking a day's items:
- Use EOD first (Against BOD plus NW). Use NOON for items EOD lacks, and BOD only when it is the only slot that day (then IP tasks become "Worked on X").
- Keep `CMP`, which becomes the past tense of the outcome, or of the description when there is no outcome. Keep `IP`, which becomes "Worked on <description>".
- Drop `NS`, `DEF`, `CAN`, plain `BLK`, and the CF, BLK, RPL, DEV, Tomorrow's Focus, Availability and NA sections, plus "None" and "NO TASK ASSIGNED".
- For free text from chat, keep past-tense lines and `=>` bullets. Drop lines starting with `will`, `next`, `tomorrow`, `plan to` or `need to`.

Writing each line:
- Strip `[Tn]`, status codes, priority markers (`– H|M|L`), `(pending; continue next working day)`, and trailing "verified on staging" or "notified users".
- Run the existing `status.NormalizeTaskText` (acronyms, typos, capitalization).
- Change the leading verb to past tense. A word table covers implement, fix, test, deploy, create, update, discuss, review, develop, prepare, write→wrote, build→built, set up, analyse, debug, document, attend, support, migrate, configure, refactor, integrate and investigate. Gerunds become past tense ("Fixing" → "Fixed", "Working on" → "Worked on"), and verbs already in past tense are left alone. A line with no known verb (a noun phrase) gets "Worked on" in front.
- Keep specific names: entity, feature, PR number, environment.
- A line over about 15 words is cut at the first clause break (`;`, ` – `, `, which`, ` because`).

Per day:
- Remove duplicates across slots: compare after lowercasing, removing punctuation and dropping the leading verb, and drop a line that is contained in a longer kept line.
- Keep at most 5 lines, ordered CMP before IP and then by priority H, M, L. Anything beyond 5 is merged into one "Also worked on A, B and C" line.

Statuses written by hand often have no `[T1]` IDs ("Task title - STATUS - update"). For those:
- the task title links a task's BOD, NOON and EOD lines, so the latest slot still wins;
- a title that starts with a verb is the activity ("Create & Review User Manual" → "Created & reviewed User Manual"); after a noun-phrase title, a later part that starts with a past-tense verb is used instead;
- an `IP`, `BLK` or `DEF` update that says what was done ("BLK - Reviewed SAP screens…; awaiting SOP") contributes that part as a done line; "deferred", "shifted", "postponed" and similar do not count as work;
- done text is split at "; " and ", and <past verb>" into separate lines, and a trailing note after ";" that is not work ("; awaiting SOP") is dropped.

Golden tests use the three before/after examples in the timesheet-sync skill, plus a round trip through the agent's own formatter. On the real November 2026 statuses (28-Nov and 30-Nov), the rule-based lines came out close to the AI-written ones from timesheet-sync.

Known limit: the lines will read rougher than the AI-written ones. A `preview` fill and manual `timesheet DD-Mon:` entries are how the user fixes a day before or after a fill.

## Storage (`internal/timesheet/store.go`)
- The folder defaults to `<exe dir>/timesheets/`. It can be set (`timesheet_dir`) to timesheet-sync's own `timesheets/` folder so both tools share one record.
- `activities.json` keeps the timesheet-sync schema `{month, updatedAt, days:{date:{activities, filledAt}}, gaps:[]}` and adds an optional `source` per day (`statuslog|history|chat|manual`). `hrms.mjs` ignores unknown keys, so it stays compatible.
- Merge rules (as in the skill):
  - A day with no `filledAt` is replaced.
  - A filled day is kept unless the user named it in `overwrite`.
  - A `manual` day is never auto-replaced.
  - Only the HRMS driver sets `filledAt`, after the reload check.
- `activities.md` is rendered in the same table layout as `hrms.mjs render`.

## HRMS driver port (`internal/hrms`)
| hrms.mjs | Go port |
|---|---|
| `chromePath()` candidates | Same list. `chrome_path` config overrides it. |
| `connect()`: probe `:9333/json/version`, otherwise spawn Chrome with `--remote-debugging-port --user-data-dir` | Same. Chrome is started detached so it outlives the job and keeps the login. Then `chromedp.NewRemoteAllocator`. |
| `timesheetPage()` login loop | Same states. It submits `form[action="/ilogin"]` with `hrms_email` once. On a Google sign-in page it sends a progress message to chat and waits up to `hrms_login_timeout_sec`. On the first run it finds `a[href^="/timesheet/"]` and saves it to config. |
| `ensureMonth()`, `tagRows()` | The JavaScript bodies are copied as Go string constants and run with `chromedp.Evaluate`. Choosing a dropdown option sets `value` and fires `input` and `change`, as Playwright's `selectOption` does. |
| `fill`: `ta.fill(text)` + `change` + blur | Focus, select all, then CDP `Input.insertText` (what Playwright's `fill` uses), then fire `change`, blur, and wait `hrms_save_delay_ms`. |
| Reload and verify | Same. Result codes are `FILLED ALREADY HAS_OTHER_TEXT NO_ROW LOCKED NOT_SAVED WOULD_FILL`. |
| Gaps line | Same: dates that have an HRMS row but no activities go into `gaps` and the chat report. |
| `inspect` | `status-agent.exe --timesheet inspect` writes `.debug/inspect.json`, `page.html` and `page.png`. |

Port 9333 and the profile folder can be set in config. Pointing `hrms_profile_dir` at `../timesheet-sync/.chrome-profile` reuses the existing HRMS login. The two tools must not run at the same time.

Dependency note: `go.mod` has no dependencies today. This adds `github.com/chromedp/chromedp` and its `cdproto`, which makes the exe roughly 6–8 MB bigger.

## Concurrency and state
- Only one job runs at a time: an `atomic.Bool` on the Scheduler, and its month is recorded in `state.json` as `timesheet_job`.
- The job never touches `s.state` directly. Progress and result messages go through a buffered channel, and `Tick` posts them with `sendAndTrack`, so `SentMessageIDs` changes only on one goroutine. Messages can be delayed by up to one poll interval (15 s).
- The job context comes from the worker's root context. Stopping the agent cancels the job, and Chrome stays open.
- `cmd/status-agent/main.go` currently has its own copy of the tick loop. Change it to call `ui.RunLoop`, so the background worker and the foreground UI run both start jobs the same way.
- A waiting preview is stored in `state.json` as `timesheet_pending` `{month, overwrite, dates, asked_at}`, so it survives a restart. It expires 60 minutes after it was posted (also across midnight); the agent then posts "Timesheet | The … preview expired without a reply".
- Yes/No routing: the agent can also be waiting on the working-day question or the open-task completion question. A plain `yes`/`no` answers whichever of those prompts was sent most recently. `yes fill` and `cancel timesheet` always answer the timesheet preview.
- If the agent restarts while `timesheet_job` is set, it posts "Timesheet | the previous run was interrupted; send the command again". Re-running is always safe because of the merge rules.
- Replies longer than about 3,500 characters are split into several messages, one block of days per message.

## Config and UI
New `config.Config` fields with defaults. Old `config.json` files still load because a missing field takes its default.

| JSON key | Default | UI |
|---|---|---|
| `timesheet_enabled` | `true` | Yes/No |
| `hrms_url` | `https://hrms.algorisys.com` | text |
| `hrms_email` | value of `email_id` | text |
| `hrms_timesheet_url` | empty: found automatically on the first fill and remembered in `<timesheet_dir>/hrms.local.json` | text (optional override) |
| `chrome_path` | auto-detect | text (optional) |
| `hrms_profile_dir` | `<exe dir>/hrms-chrome-profile` | text |
| `hrms_debug_port` | `9333` | number |
| `timesheet_dir` | `<exe dir>/timesheets` | text |
| `hrms_login_timeout_sec` / `hrms_save_delay_ms` | `300` / `1500` | advanced |

## Rules
- TS-01: Commands are recognized only from human messages that pass the existing own-message, BOT and agent-text filters. They are handled before working-day, paused-day and BOD/NOON/EOD handling, so a command is never parsed as task pointers. Commands work on paused (non-working) days too.
- TS-02: The month resolves to the most recent such month that is not in the future. A future month is refused with a reply.
- TS-03: Only the command sender's messages, and the agent's own formatted statuses, are used as sources.
- TS-04: Per day, the source priority is manual, then status log, then history, then chat.
- TS-05: Activity lines follow the summarizer rules above: past tense, 1–5 lines a day, no status codes, no plans or blockers.
- TS-06: A non-empty HRMS box is never overwritten unless that date is in `overwrite`.
- TS-07: `filledAt` is set only after a reload shows the saved text.
- TS-08: The agent never submits the timesheet, never touches client, project or in/out times, and never handles a password.
- TS-09: Only one timesheet job runs at a time, and a job never blocks status polling.
- TS-10: The reply reports counts by result code, the dates with `HAS_OTHER_TEXT` (with their current text), `NO_ROW`, `NOT_SAVED`, and gaps, along with the exact command to fix each.
- TS-11: A fill command containing `preview` performs no HRMS actions until the user replies Yes. Without `preview` the fill starts straight away.
- TS-12: Every agent message starts with `Timesheet |` and is ignored as input.
- TS-13: Only the agent's Space (`space_chat_id`) is read for statuses.
- TS-14: A plain Yes/No answers the most recently sent pending prompt (working-day, open-task completion, or timesheet preview). `yes fill` and `cancel timesheet` always go to the timesheet preview, which expires 60 minutes after it was posted.

## Implementation phases
**Phase 0: IFB → ALGO rename (done in this change)**
- Go module `algo-daily-status`. Files `ALGO_Daily_Status.txt` and `ALGO_Daily_Status_History.md`. UI title, history header and docs updated.
- `config.MigrateLegacyHistory` renames an existing `IFB_Daily_Status_History.md` on first start, so carry-forward history is kept. Covered by a test.

**Phase 1: collect and summarize, preview only (no HRMS)**
1. `internal/status/statuslog.go`: append JSONL from every publish path, with a test.
2. `internal/timesheet/history.go`: history Markdown parser, with fixture tests.
3. `chat.ListMessagesRange`: filter and pagination, with `httptest` tests.
4. `internal/timesheet/command.go`: grammar and month resolution, with table tests.
5. `internal/timesheet/summarize.go`: rules and golden tests.
6. `internal/timesheet/store.go`: activities.json/.md and merge rules, with tests.
7. Job runner and results channel in the Scheduler. `fill timesheet … preview` works end to end up to the "Reply Yes" question.
8. Refactor `main.go` to use `ui.RunLoop`.

**Phase 2: HRMS driver**
1. Spike first: check that the detached `--worker` (`CREATE_NO_WINDOW | DETACHED_PROCESS`) can start a visible Chrome window on the user's desktop and attach to it. **Done (03-Dec-2026):** Chrome started by a worker launched with those exact flags gets a normal visible top-level window, so the Google sign-in can be completed there.
2. `internal/hrms`: connect, login loop, `ensureMonth`, `tagRows`, fill, verify, inspect.
3. `--timesheet fill|read|inspect --month YYYY-MM [--dates] [--dry-run] [--overwrite]` CLI.
4. Fixture test: `httptest` serves a fake HRMS page (month and year dropdowns, dated rows with textareas, auto-save to `localStorage`) and a headless chromedp run fills and checks it.
5. Parity check on real HRMS: run `--dry-run` for November and compare the `WOULD_FILL` and `HAS_OTHER_TEXT` sets with `node scripts/hrms.mjs fill --month 2026-11 --dry-run`.

**Phase 3: chat fill end to end**
1. `fill timesheet …` (straight away), the Yes/No step after a preview with its routing and expiry, `overwrite`, `timesheet DD-Mon: …`, and `timesheet status`.
2. Login prompt relayed to chat, the result report, and message splitting.
3. The HRMS Timesheet section in the config UI.
4. Docs: LOGIC.md §6, this spec's status → Agreed, and an INSTALLATION.md step for first HRMS sign-in.

## Test plan
- Unit: command parsing (with and without `preview` in any position), Yes/No routing when several prompts are pending, preview expiry, including the year boundary (`december` sent on 02-Jan-2027 means 2026-12); history parser on both line layouts; summarizer golden outputs; merge rules (filled, manual, overwrite); Chat paging and the sender filter.
- Integration: Scheduler test with the fake chat client. A command sent before BOD must not become a BOD, and the job result is posted on the next Tick.
- Browser: the fake HRMS page test above runs in CI, headless.
- Manual acceptance: `fill timesheet for november preview`, check the lines, reply Yes, and watch it fill real HRMS. Then run `fill timesheet for november` again to confirm it fills straight away and reports `ALREADY`. All working days end up `FILLED` or `ALREADY`, gaps are listed, and nothing is submitted.

## Risks and open questions
- **Statuses outside the agent's Space.** Only `space_chat_id` is read for now. Statuses posted in another Space (for example a project group) are missed, and those days show up as gaps to fill with `timesheet DD-Mon: …`. If this turns out to be common, add an optional `timesheet_source_space_ids` list later.
- **Chrome from the background worker.** Checked (Phase 2 step 1): the window is visible. Note that **Stop Agent** ends the worker's process tree, which also closes that Chrome window; the HRMS login is kept in the profile folder either way.
- **HRMS page changes.** All selectors are in one file, and `--timesheet inspect` gives the same debugging help as today.
- **Rule-based wording quality.** Covered by a `preview` fill, manual day entries, and golden tests built from real data.
