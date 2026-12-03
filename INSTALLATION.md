# Algo Daily Status Agent — Complete Setup & Installation Guide

This guide walks a new user from zero to a running portable `status-agent.exe` on Windows.

---

## Step 1: Create a Google Chat Space & Webhook

1. Open [Google Chat](https://chat.google.com/) and click **New chat → Create a space**.
2. Name the space (for example, `Daily_Status_Update`) and click **Create**.
3. **Get your Space Chat ID**:
   - Open the space in your browser and look at the URL:
     `https://mail.google.com/chat/u/0/#chat/space/AAQANHyHZ4w`
   - Your **Space Chat ID** is `spaces/` followed by that ID:
     `spaces/AAQANHyHZ4w`
4. **Create an Incoming Webhook** *(recommended for compact formatting)*:
   - Click the space name at the top → **Apps & integrations → Webhooks → Add webhooks**.
   - Enter a name (e.g., `Daily Status`), optionally add an avatar URL, and click **Save**.
   - Copy the generated **Webhook URL** (`https://chat.googleapis.com/v1/spaces/.../messages?key=...&token=...`).

---

## Step 2: Enable the Google Chat API

1. Open the [Google Cloud Console](https://console.cloud.google.com/).
2. Select an existing project or click **New Project** and create one.
3. In the top search bar, search **Google Chat API**, open it, and click **Enable**.

---

## Step 3: Configure the OAuth Consent Screen

1. In Google Cloud Console, go to **APIs & Services → OAuth consent screen** (or **Google Auth Platform → Branding / Audience**).
2. Choose **User Type**:
   - **Internal** *(recommended for Google Workspace accounts)*: Only your organization can use it, and tokens do not expire every 7 days.
   - **External** *(for personal `@gmail.com` accounts)*: Leave publishing status as **Testing**.
3. Fill in **App name** (e.g., `Algo Daily Status`), **User support email**, and **Developer contact email**, then save.
4. Go to **Scopes** (or **Data Access**) → **Add or remove scopes**, search for **Google Chat API**, and add:
   - `https://www.googleapis.com/auth/chat.messages.readonly`
   - `https://www.googleapis.com/auth/chat.messages.create`
5. If you chose **External**, go to **Audience / Test users → + Add users** and add your Google email address.

---

## Step 4: Generate the OAuth 2.0 Client ID

1. Go to **APIs & Services → Credentials → + Create Credentials → OAuth client ID** (or **Google Auth Platform → Clients → Create Client**).
2. Set **Application type** to **Desktop app**.
3. Enter a **Name** (e.g., `Algo Status Desktop`) and click **Create**.
4. Immediately click **Download JSON** (or copy both the **Client ID** and **Client secret**).
   > **Note:** Google only lets you view or download a client secret once at creation time. If you lose it later, open the client and click **+ Add secret**.

---

## Step 5: Set Up & Configure `status-agent.exe`

1. Copy `status-agent.exe` into any folder on your Windows PC (for example, `C:\Tools\Algo_daily_status\`). No hardcoded paths are required.
2. Double-click `status-agent.exe` (or run `.\status-agent.exe` in PowerShell).
3. Your browser opens the **Configuration & Control Panel** automatically.
4. Fill in the fields:
   - **Name** & **Email ID**: Your name and Google email.
   - **OAuth 2.0 Client ID** & **Client Secret**: Paste them, or click **Choose File** to import your downloaded `client_secret_*.json`.
   - **Space Chat ID**: `spaces/<your-space-id>` (from Step 1).
   - **JSON Token Path**: Leave as the default `token.json` inside your EXE folder.
   - **Webhook Link**: Paste the Webhook URL from Step 1.
   - **Morning / Noon / EOD Status Times**: Set your preferred 24-hour times (defaults: `10:00`, `13:00`, `18:30`).
   - **Snooze Interval** *(minutes, default `10`)* & **Fallback Time** *(minutes, default `5`)*.
   - **Time Zone**: Default `Asia/Kolkata` (or any IANA timezone).
   - **Grammar Check** & **Rephrase Check**: Tick to enable automatic typo/acronym cleanup and action phrasing.
   - **Task Default Priority**: Tick one of `H`, `M`, or `L`.
   - **Ask for Next Day Schedule**: `Yes` or `No`.
   - **Background Run**:
     - **Enable**: Keeps the agent running in Task Manager even after you close the UI.
     - **Disable**: Runs the agent only while the UI tab is open and stops when closed.
   - **Log Location**: Folder where `status-agent.log` will be saved (default `<exe-folder>\logs`).
   - **HRMS Timesheet** *(optional, see Step 8)*: keep the defaults. Set **HRMS Login Email** only if it differs from your Email ID, and **Chrome Path** only if Chrome is installed somewhere unusual.
5. Click **Save Configuration** (writes `config.json` next to `status-agent.exe`).
6. Click **Authorize OAuth Token**, sign in with your Google account in the new tab, and click **Allow**. Wait until **Token ready** appears.

---

## Step 6: Start the Agent

1. Click **Save & Start Agent** in the UI.
2. Check the status badge at the top right:
   - In **Background Run = Enable** mode, it shows `Running in Background (PID ...)`. You can close the browser tab; the agent stays active in Task Manager.
   - In **Background Run = Disable** mode, it shows `Running (UI Session)` and stops automatically when you close the browser tab.
3. Click **Stop Agent** at any time in the UI to stop the worker.
4. Runtime and error logs appear in `<Log Location>\status-agent.log` and in the **Runtime & Error Logs** box at the bottom of the UI.

---

## Step 7: Daily Workflow

- **Morning (BOD)**:
  - Sends reminders from **Morning Status Time** for 30 minutes on your **Snooze Interval** until you reply with task pointers.
  - Reminders include pending Carry Forward items from the previous day.
  - Put `IP` in front of or at the end of the task you are starting (`IP - Task` or `Task -IP`). That task becomes `[T1]` under `Planned Work:`, and remaining tasks become `[T2]`, `[T3]`, etc. under `CF (Carry Forward):`.
- **Midday (NOON)**:
  - Pointers posted between BOD and **Noon Status Time** are compiled automatically at Noon.
  - If no pointers were posted, an alert is sent; if unanswered within **Fallback Time**, BOD status is adapted into NOON format.
  - If a previously open `IP` task wasn't updated in your pointers, the agent asks whether it is completed (`Yes`/`CMP`) or deferred (`No`/`DEF`) before posting.
- **End of Day (EOD)**:
  - Collects pointers since Noon, compiles at **EOD Status Time** (or sends an alert with **Fallback Time**), and logs the update to `ALGO_Daily_Status_History.md`.
- **Next Working Day**:
  - If **Ask for Next Day Schedule** is `Yes`, asks after EOD whether tomorrow is a working day (`Yes` continues tomorrow, `No` pauses tomorrow and re-asks after EOD tomorrow, and no reply re-asks at `09:30 AM` the next morning).

---

## Step 8: Fill Your HRMS Timesheet from Chat

Requires Google Chrome on this PC. Nothing extra to install.

1. In your status Space, type `fill timesheet for november` (or `fill timesheet for november preview` to see the lines first and reply `Yes` to fill).
2. The agent replies with one line of activities per day, built from your BOD/NOON/EOD statuses.
3. A Chrome window opens on your PC with its own profile (`hrms-chrome-profile` next to the EXE). The first time, if Google asks you to sign in, do it in that window; the agent posts a reminder in the chat and waits up to 5 minutes. Later runs reuse the login.
4. The agent fills only the empty **Activities** boxes, reloads the page to confirm, and posts a summary:
   - days that already had different text are left alone; send `fill timesheet for november overwrite 07-Nov` to replace them;
   - days in HRMS with no status are listed; reply `timesheet 10-Nov: <what you did>` or `timesheet 10-Nov: Leave`, then fill again.
5. Pressing **Submit Timesheet for Approval** in HRMS is left to you.

Activities are saved in `timesheets\<year>\<MM-Month>\activities.json` (same format as timesheet-sync). Type `timesheet status` to see the last run, or `cancel timesheet` to stop.

---

## Optional: Building from Source & CLI Flags

```powershell
go test -count=1 ./...
go build -o status-agent.exe ./cmd/status-agent
```

- `.\status-agent.exe` — Opens the configuration UI in your browser.
- `.\status-agent.exe --worker` — Runs the headless worker directly using `config.json` (or `.env`).
- `.\status-agent.exe --auth` — Runs the OAuth sign-in flow in the terminal.
- `.\status-agent.exe --start-at HH:MM --state test_state.json` — Runs with a simulated clock for testing.
- `.\status-agent.exe --timesheet preview --month 2026-11` — Prints the activity lines for a month without touching HRMS.
- `.\status-agent.exe --timesheet fill --month 2026-11 [--dates 2026-11-02,2026-11-03] [--overwrite] [--dry-run]` — Fills HRMS from the command line.
- `.\status-agent.exe --timesheet read --month 2026-11` — Shows what is in each day's Activities box in HRMS.
- `.\status-agent.exe --timesheet open` / `inspect` — Opens HRMS in the timesheet Chrome window / saves the page structure to `hrms-debug\` if HRMS's layout changes.
