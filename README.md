# remoteclaude

[![CI](https://github.com/uofm-matt/remoteclaude/actions/workflows/ci.yml/badge.svg)](https://github.com/uofm-matt/remoteclaude/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Start a Claude Code Remote Control session on your computer from your phone, in
any of your project directories, with that project's full context. No SSH, no VS
Code left running, no Tailscale on the host. Runs on macOS or Linux.

Anthropic's Remote Control lets you *drive* a Claude Code session from the Claude
mobile app — but the session has to already be running, started at your computer in
one project's directory. So you can pick up what you left running; you can't start a
fresh session, switch to another project, or spin up a new one without going back to
your desk. remoteclaude closes that gap: it starts, switches, and creates sessions
from your phone.

You'll need Claude Code on the host (macOS or Linux), a Claude plan with Remote
Control, the Claude mobile app to drive sessions, and a claude.ai login (OAuth — API
keys won't open Remote Control).

<p align="center">
  <img src="docs/launcher.png" width="300"
       alt="The launcher on a phone: a searchable project list, each row showing its git branch and whether a session is live, working, or waiting.">
</p>

## What it does

A small always-on web server on the host shows a searchable list of every
directory under `~/projects` (plus any extra roots, from `RC_PROJECT_ROOTS` or the
picker's **+ root** link), grouped into Live, Recent, Pinned and All bands, with a badge
for how each live session was started (launcher, external remote control, desktop). A
settings link holds two switches: fork the thread on resume, and isolate each session in
its own git worktree. Tap one and it launches claude with Remote Control
in that project's root (resuming the project's last thread when one exists),
held in a detached `tmux` session so it survives the HTTP request returning. The session shows up in the Claude app under Code with a green
dot, and you drive it from there. Because it launched in the project root, it
loads that project's `CLAUDE.md`, `.claude/` settings, and project MCP exactly
like the VS Code extension (and re-reads `CLAUDE.md` — global and project — on
every launch, so edits are live on the next tap).

By default each tap **resumes the project's most recent thread** (`claude
--continue`), so the phone opens where you left off. Launch is **idempotent**: if the
project already has a live session in any form (a launcher tmux session, a
`claude --remote-control` started in a terminal, or a plain desktop claude), the tap
starts nothing and says which kind is live, and it never closes a desktop session. To
replace one, stop it (the ✕) and launch again. Every launched session is pinned to
`claude-sonnet-5-6` (Sonnet 5.6) with `--model` (`RC_MODEL`), because a resumed thread otherwise keeps
whatever model it last ran on; the picker's model dropdown, or `/launch?model=`, picks
another allowlisted model for that one launch. `RC_RESUME` sets the resume mode. See
[RUNBOOK.md](RUNBOOK.md#resume--idempotent-launch).

You can also create a new project from the interface: tap the **+** button (or
type a name that matches nothing and pick the "create & start" row). It makes the
folder under `~/projects`, runs `git init`, writes a starter `CLAUDE.md`, marks
the directory trusted, and launches the session.

When a phone-driven turn is running on a repo you also have open locally, a desk
indicator (a zsh prompt tag, and working/waiting dots in the launcher) tells you,
so you don't edit the same files out from under it. And launching claude at the
desk while a phone session owns that project is guarded too: source
[`rc_guard.sh`](rc_guard.sh) (bash or zsh) in your claude wrapper and it stops first, offering
to attach to the running session, take it over at the desk, or start a separate
fresh one — instead of dying on the thread the phone session is holding.

## File share

Tell a session to drop a file in `~/rc-share` and grab it from your phone: the launcher
serves that one directory at `/files` — browse, download, and upload, each with a live
status line and a confirmation when it lands (same token gate,
`realpath`-confined, never your other projects). The share is read-write, not read-only: a
token holder can upload and replace files, so never leave secrets in it. Copy files in rather than symlinking them — a symlink into a
project resolves outside the share and is refused over HTTP by design. For a real drive
letter on a Windows machine, share `~/rc-share` over macOS SMB and `net use` it (by IP)
over the same subnet route. See [RUNBOOK.md](RUNBOOK.md).

## Session API

Other sessions and scripts can drive the launcher over the same HTTP routes the picker
uses. Every route except `/version` needs the token (`?token=` or the cookie), and
`/launch` and `/stop` return the picker page unless you add `json=1`. `proj` is the bare
directory name under `~/projects`. A script passes `?token=`, since the cookie alone does not
open `/launch`, `/stop`, `/create`, `/addroot` or `/settings`.

| Route | What it does |
|---|---|
| `/launch?proj=P[&model=M]` | Start P's session. `{"status":"launched"}`, `{"status":"already","kind":"tmux\|extrc\|desk"}` (nothing started; a `note` says a requested `model` was not applied), or `{"status":"failed","reason":...}`. `M` is `sonnet`, `opus`, `haiku`, `fable` (each pinned here to one exact ID) or the pinned `sonnet55`, `sonnet5`, `opus55`, `opus5`, `haiku45`, `fable51` or one of the full IDs those name; anything else fails with that list. Default is the `RC_MODEL` pin. |
| `/stop?proj=P[&desk=1]` | Close P's remote-control session, launcher tmux or external. `stopped`, `idle` (nothing matched), or `failed`. It never touches a desktop claude unless `desk=1`. |
| `/status` | JSON: `projects`, `running` (launcher tmux), `extrc`, `desk`, per-session `states`, `git`, `roots`, `login`, `settings`, and the pinned `model`. |
| `/create?proj=P[&model=M]` | Make the project, then launch it on `M` (same values as `/launch`). An unknown `M` fails before anything is made. |
| `/settings?name=fork\|worktree&on=0\|1` | Persist one of the two launcher switches. |
| `/addroot?path=D` | Register an extra project root. |
| `/version` | Unauthenticated build stamp, used by the watchdog. |

`api/current.yaml` describes every route in OpenAPI, and `tests/contract` holds a running server to
it. `api/README.md` covers both, and the `/api/v1` draft for a native app.

## Android app

Optional. The [`android/`](android/) subproject is a native app for the Go server's v1 API over
HTTPS: projects, sessions, and files that keep moving with the app closed. It needs
`./install.sh --https` and one device token per phone. It's a sideloaded APK, no Play Store.
Build and install steps in [android/README.md](android/README.md).

## Why per-project launch

`claude remote-control` is rooted at its launch directory, so switching projects
genuinely requires a per-directory launch. With dozens of projects, a daemon per
project doesn't scale, and a single server over the parent folder would read
files but wouldn't anchor any one project's `CLAUDE.md`/`.claude/`. On-demand
launch in the project root is the only model that preserves full per-project
context. One server already accepts many concurrent sessions within a directory,
so the launcher only handles switching between projects.

## Components

| File | Role |
|---|---|
| `rc_launcher.py` | Token-guarded web server: launch, stop, live status, create-new-project, add-root, the settings switches, and `/files` browse/download/upload of `~/rc-share`. Runs under launchd (macOS) or systemd --user (Linux). The HTTP tier only — the work behind each route lives in the modules below. |
| `rc_sessions.py` / `rc_share.py` | The launcher's two clusters: starting, describing and closing phone-driven sessions; and the `~/rc-share` file share (what a path may reach, how a directory is listed, the abandoned-upload sweep). |
| `rc_config.py` / `rc_tmux.py` / `rc_git.py` / `rc_desk.py` / `rc_trust.py` (+ leaves `rc_claude.py`, `rc_paths.py`, `rc_state.py`) | Leaves both clusters share: the env-derived settings (except the launch switches in `rc_settings.py`) plus the audit log and TTL cache; the tmux verbs (also used by `rc_guard.py`); per-project branch/dirty and the opt-in snapshot; the desk-claude scan and takeover; the trust flag a first launch needs; the `claude auth status` contract; the turn-state vocabulary. |
| `rc_settings.py` | The launch policy: the phone-editable fork/worktree switches (persisted beside the token), the pinned model `RC_MODEL`, and the `/launch?model=` allowlist. |
| `rc_http.py` | Request framing under the handler: a target that parses (else 400), numeric headers that are ASCII numbers, and the per-request boundary that turns an unexpected error into a 500 plus a traceback instead of a dropped connection. |
| `rc_templates.py` / `rc_page.py` / `rc_files_page.py` (+ `rc_upload.js`, `rc_download.js`, `rc_theme.js`) | The embedded frontend: the chunks both pages share and the per-request fill, then one file per page; the JS files carry the resumable-upload policy, the download size-cap decision and the light/dark choice (a slider in the launcher's settings, saved in localStorage, applied from `<head>` on both pages), pure and `node --test`-covered. |
| `rc_state_hook.py` | Claude hook recording a remote session's turn state (working/waiting/idle) for desk-side awareness. |
| `rc_status.py` / `rc_prompt.zsh` | Reader + opt-in zsh prompt tag showing when a remote turn is live in your current repo. |
| `rc_guard.py` / `rc_guard.sh` | Opt-in desk-side launch guard (logic in Python, one shim for bash and zsh): wraps your `claude` so it offers attach / takeover / fresh instead of launching blind into a live phone session's thread. |
| `rc_healthcheck.py` | Watchdog, every 30 min: the `claude auth status` login, free disk space (alerts under 5 GiB), and a `/version` GET for launcher liveness; notifies (desktop + optional ntfy) on any. Once a day it also reads, over HTTPS, when the login of `rcgo login` ends, if there is one. |
| `go/` | The same HTTP surface in Go, plus HTTPS with a private CA and the v1 API (`api/`). `./install.sh --https` runs it beside the launcher for the Android app. |
| `install.sh` / `uninstall.sh` | Service setup and teardown; generates the token outside the repo, registers the state hook. |
| `RUNBOOK.md` | Full setup, daily use, login recovery, and design notes. |

## Install

```sh
git clone https://github.com/uofm-matt/remoteclaude.git
cd remoteclaude
./install.sh
```

It needs Python 3.12 or newer. It installs `tmux` if missing, generates a token (stored at
`~/.config/rc-launcher/token`, never in the repo), registers the state hook,
loads the service (launchd on macOS, systemd --user on Linux), and prints the
page's address plus the remaining host-specific steps. See [RUNBOOK.md](RUNBOOK.md)
for the complete walkthrough, including the network setup and how to recover if
the login lapses while you're away.

## Security

The launcher's page answers on the computer itself only, and is guarded by a random token kept
in a `0600` file outside the repo (`~/.config/rc-launcher/token`) — never in version control,
the service files, or CI. The token is sent once (URL or bookmark),
stored as an HttpOnly cookie, then dropped from the URL so it stays out of logs
and history. A phone uses the Android app, over HTTPS with a token of its own. Without the app,
`RC_LAUNCHER_BIND=0.0.0.0 ./install.sh` puts the page on the network, where the token crosses it
in plain HTTP. Reach either over your LAN or a VPN/subnet route; don't expose the ports
directly to the internet. Remote Control sessions need the claude.ai OAuth login
(API keys won't open them).

## License

MIT — see [LICENSE](LICENSE).
