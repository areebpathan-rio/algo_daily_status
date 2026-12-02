# ALGO Daily Status Agent

Status: Agreed
Owner: Areeb Pathan

## Purpose
Automate daily BOD (10:00), NOON (13:00), and EOD (18:30) status reminders, pointer collection, strict formatting per `ALGO_Daily_Status.txt`, Google Chat Space posting, Markdown history logging, and next-working-day confirmation using Go and Google OAuth 2.0.

## Scope
In:
- OAuth 2.0 Desktop authentication (`chat.messages.readonly`, `chat.messages.create`) for a single configured Google Chat Space.
- Polling the configured Space for user replies and ignoring messages posted by the agent itself.
- BOD 10-minute snooze alerts (10:00 to 10:30), NOON pointer compilation or 5-minute fallback (13:00 / 13:05), and EOD pointer compilation or 5-minute fallback (18:30 / 18:35).
- Next-working-day confirmation after EOD, with 09:30 next-day follow-up if unanswered and paused-day 18:30 re-check if "No".
- Formatting strictly per `ALGO_Daily_Status.txt` with at most one task in `IP` at any time.
- Appending finalized updates to `ALGO_Daily_Status_History.md` and persisting daily state in `state.json`.

Out:
- Multi-user or multi-space routing.
- Web UI or database persistence.

## Rules
- STAT-01: Config validation fails fast if `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, or `GOOGLE_CHAT_SPACE_ID` is missing or empty, or if `POLL_INTERVAL_SECONDS` is out of range (`5..300`).
- STAT-02: Task formatting follows `ALGO_Daily_Status.txt` (`BOD | Date: DD-MMM-YYYY`, `NOON | Date: DD-MMM-YYYY`, `EOD | Date: DD-MMM-YYYY`) with no extra bullets or markdown bolding.
- STAT-03: At most one task is marked `IP` at a time; if a new `IP` task is added, any prior `IP` task transitions to `DEF`.
- STAT-04: BOD sends reminders at 10:00, 10:10, 10:20, and 10:30 until the user posts task pointers; as soon as pointers arrive, reminders stop and BOD status is posted and logged.
- STAT-05: Pointers posted between BOD and 13:00 are compiled at 13:00 into NOON status automatically without sending an alert.
- STAT-06: If no pointers are posted between BOD and 13:00, a NOON alert is sent at 13:00; if the user replies before 13:05, NOON status is posted from the reply; otherwise at 13:05 BOD status is adapted to NOON format and posted.
- STAT-07: Pointers posted between NOON and 18:30 are compiled at 18:30 into EOD status automatically without sending an alert.
- STAT-08: If no pointers are posted between NOON and 18:30, an EOD alert is sent at 18:30; if the user replies before 18:35, EOD status is posted from the reply; otherwise at 18:35 NOON status is carried forward into EOD format and posted.
- STAT-09: After EOD is finalized, the agent asks whether tomorrow is a working day.
- STAT-10: Replying "Yes" keeps tomorrow active; replying "No" pauses tomorrow's status alerts and schedules a re-ask after 18:30 on the paused day.
- STAT-11: If the working-day question is unanswered on the day it was asked, the agent asks again at 09:30 the next morning before BOD.
- STAT-12: Agent-posted messages are tagged/tracked so polling never treats the agent's own alerts or formatted statuses as user task pointers.
- STAT-13: Before posting NOON or EOD, if a previously open `IP` task was not explicitly given a final status in the new pointers, the agent asks whether that task is completed (`CMP`) or not (`DEF`) and updates its status from the reply (or falls back after 5 minutes).
- STAT-14: BOD reminders include Carry Forward tasks from the previous day (from state or `ALGO_Daily_Status_History.md`), and `ParsePointers` recognizes status tags (such as `IP`) placed either in front of or at the end of a task line.
- STAT-15: At BOD, the task marked `IP` is placed first as `T1`, and all remaining tasks are numbered sequentially (`T2`, `T3`, ...).
- STAT-16: In BOD output, only the `IP` task is listed under `Planned Work:`; all other tasks (`NS`/`DEF`) are listed under `CF (Carry Forward):`.
- PORT-01: All default file and log paths resolve relative to the executable directory (no hardcoded local machine paths).
- PORT-02: `AppConfig` stores and validates all 18 UI fields (`Name`, `EmailID`, `OAuthClientID`, `OAuthClientSecret`, `SpaceChatID`, `TokenFile`, `WebhookURL`, `MorningTime`, `NoonTime`, `EODTime`, `SnoozeMinutes`, `FallbackMinutes`, `Timezone`, `GrammarCheck`, `RephraseCheck`, `DefaultPriority`, `AskNextDaySchedule`, `BackgroundRun`, `LogLocation`).
- PORT-03: `GrammarCheck` and `RephraseCheck` toggles control whether `NormalizeTaskText` applies grammar/typo fixes and rephrasing.
- PORT-04: `DefaultPriority` (`H`, `M`, or `L`) sets the priority of tasks that do not specify an explicit priority tag.
- PORT-05: `AskNextDaySchedule` (`true`/`false`) controls whether the agent sends the post-EOD next-working-day question; when `false`, the next day remains active automatically.
- PORT-06: Schedule times (`MorningTime`, `NoonTime`, `EODTime`, `SnoozeMinutes`, `FallbackMinutes`) are configurable and drive the scheduler windows.
- PORT-07: Runtime and error logs are written to `<LogLocation>/status-agent.log`, and `BackgroundRun` controls detached background execution vs UI-tied foreground execution.
