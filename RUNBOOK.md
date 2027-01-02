# Remote Control launcher

Start a Claude Code **Remote Control** session on the Mac from your phone, in
any one of dozens of project directories, with that project's full context —
without SSH, without leaving VS Code running, and without the Mac running
Tailscale.

> **Host:** this runbook is written for the macOS (launchd) host. `install.sh`
> also targets Linux via `systemd --user`; the daily-use, security, and design
> sections apply to both. Only the launchd, `pmset`, and auto-login specifics are
> macOS-only.

## How it works

- A tiny always-on web server on the Mac (`rc_launcher.py`) shows a searchable
  list of every directory under `~/projects`. Tap one.
- That launches claude **in the project's root** — `claude --continue
  --remote-control <project>` when a desk-resumable thread exists, else the fresh
  flag form `claude --remote-control <project>` (never the `remote-control`
  subcommand for same-dir: it births relay-only threads nothing can resume) —
  held in a detached `tmux` session so it survives the request returning.
- The session shows up in the **Claude app → Code** with a green dot. You drive
  it from there. Because it launched in the project root, it loads that project's
  `CLAUDE.md`, `.claude/` settings and project MCP exactly like the VS Code
  extension does.
- The phone's app reaches the Go server at the Mac's LAN IP (`<mac-lan-ip>:8788`, HTTPS)
  through the **Tailscale subnet route on your router** — the Mac itself needs no
  Tailscale. The Claude app reaches the RC sessions over Anthropic's own relay,
  so that path needs nothing from you.

Per-project switching genuinely requires a per-directory launch: `claude
remote-control` is rooted at its launch cwd. One server already accepts up to 32
concurrent sessions *within* a directory, so the launcher only handles switching
*between* projects.

## What runs on the Mac

This is the whole Mac-side footprint. Take the network items to ops-notes.

| Piece | What | State |
|---|---|---|
| `rc_launcher.py` + `com.matt.rc-launcher` LaunchAgent | always-on web server, one cheap process, binds `127.0.0.1:8787`, token-guarded | installed by `install.sh` |
| `rc_healthcheck.py` + `com.matt.rc-healthcheck` LaunchAgent | health watchdog, every 30 min: `claude auth status` (login), free space (< 5 GiB alert), and a `/version` GET (launcher wedged/down), and once a day when the login of `rcgo login` ends; notifies on any | installed by `install.sh` |
| `rcgo` (built from `go/`) + `com.matt.rc-https` LaunchAgent | the Go server, for the Android app over HTTPS on `8788`; same projects, sessions and share as the launcher. It opens plain `8789` too, on the Mac only | `./install.sh --https` |
| `tmux` | holds each launched RC session | `brew install tmux` (was missing) |
| `claude` binary | `~/.local/bin/claude` v2.1.258, logged in once via `/login` so the OAuth token is cached | present; confirm login |
| `pmset` | `autorestart 1`, `sleep 0`, `disksleep 0` so it powers back on and stays awake | manual (sudo) |
| auto-login | temporary, so the user session + keychain load at boot and RC can authenticate | manual (System Settings) |
| Remote Login (SSH) | optional fallback way in | manual (System Settings) |

## Module map

One job per file, and the import graph is acyclic — every arrow points down this table, so
a change to a leaf can't reach back into the launcher.

| Module | Its one job | Imports |
|---|---|---|
| `rc_claude.py` | the `claude` binary path, the `claude auth status` contract, MT | — |
| `rc_state.py` | the turn-state vocabulary (names, rank, dir, TTL) shared by hook/status/launcher | — |
| `rc_tmux.py` | tmux spoken once: the binary, `tmux()`, session naming, `has_session`, `graceful_stop` | — |
| `rc_templates.py` | the chunks both pages share, plus `fill()`/`js()` | — |
| `rc_page.py`, `rc_files_page.py` | one page template each, spliced at import | `rc_templates` |
| `rc_settings.py` | the launch policy: phone-editable fork/worktree switches, the `RC_MODEL` pin, the `?model=` allowlist | — |
| `rc_paths.py` | a folder's path in the case the disk has | — |
| `rc_config.py` | the env-derived settings (the launch switches live in `rc_settings`), `log_event`, `projects()`, the TTL-cache decorator | `rc_claude`, `rc_paths` |
| `rc_git.py` | per-project branch/dirty for the badges, and the opt-in `RC_SNAPSHOT` checkpoint | `rc_config` |
| `rc_desk.py` | finding, badging and closing desk (non-remote) and external remote-control claude sessions | `rc_config` |
| `rc_trust.py` | marking a project folder trusted in `~/.claude.json` before a launch | `rc_config` |
| `rc_sessions.py` | starting, describing and closing the sessions a phone tap drives | `rc_config`, `rc_desk`, `rc_git`, `rc_settings`, `rc_tmux`, `rc_trust` |
| `rc_share.py` | the `~/rc-share` boundary, its listing, and the `.rcpart` sweep | `rc_config`, page |
| `rc_http.py` | the listening server and one request's framing: headers, bodies, replies | `rc_config` |
| `rc_launcher.py` | the HTTP tier: auth, routing, `/files` byte-pushing | `rc_http`, `rc_sessions`, `rc_share`, `rc_tmux` |
| `rc_guard.py` | the desk-side launch guard (attach / takeover / fresh) | `rc_tmux` |
| `rc_status.py`, `rc_state_hook.py`, `rc_healthcheck.py` | standalone entry points: prompt tag, hook writer, health watchdog (login + disk + launcher liveness) | `rc_state` / `rc_claude` |
| `rc_upload.js`, `rc_download.js` | the files page's resumable-upload policy and download size-cap decision, pure and `node --test`-covered | — (spliced into `rc_files_page`) |

`rc_config` exists so the session and file-share clusters can be separate modules at all:
`launch()` reads `SHARE` and both clusters need `log_event`/`projects()`/`NAME_RE` plus the
env globals, so extracting a cluster while importing those from the launcher would have
made this repo's only import cycle. Read settings as `cfg.NAME` at call time, never
`from rc_config import NAME` — one binding per name is what lets a test (or the service)
redirect `PARENT` or `SHARE` once and have every module follow.

## Ops-notes (network side — not the Mac)

- **DHCP reservation** for the Mac (`<mac-lan-ip>`) so the address in the app stays
  valid.
- **Tailnet subnet route**: the router advertises `<lan-subnet>`, route approved
  in the tailnet admin.
- **Phone**: Tailscale app installed with "use subnet routes" on.

## Install

```sh
cd ~/projects/remoteclaude
./install.sh
```

It installs tmux if missing, generates a token (stored at
`~/.config/rc-launcher/token`, not in the repo), writes and loads the
LaunchAgent, and prints your phone URL plus the manual steps. Re-runnable.

Then, by hand:

```sh
sudo pmset -a autorestart 1 sleep 0 disksleep 0
~/.local/bin/claude          # run once, /login if not already, then /exit
```

System Settings → Users & Groups → temporary auto-login; optionally General →
Sharing → Remote Login.

The page is at `http://localhost:8787/?token=<token>`, on this computer only. The phone uses the
Android app, below.

Without the app, `RC_LAUNCHER_BIND=0.0.0.0 ./install.sh` puts the page on the network, and the
install script prints the address for the phone. Open it there, then **Add to Home Screen**. The
token opens everything and then crosses your network in plain HTTP. A re-run keeps the setting;
`RC_LAUNCHER_BIND= ./install.sh` takes the page off again.

### HTTPS for the Android app

```sh
./install.sh --https
```

It needs the Go version `go/go.mod` names or newer. Ubuntu 24.04's packaged Go is too old to
fetch it, so install Go from go.dev there. It builds the Go server into `~/.local/bin/rcgo` and runs it beside the launcher, which keeps
running untouched on 8787. The first run stops and prints the `rcgo cert` command to make the
certificate; run that, then this again. The app trusts the certificate only if its build had the
CA (`android/README.md`). Pair a phone with Google (below), or with `~/.local/bin/rcgo token new <name>`, which prints a
device token once. `rcgo token list` and `rcgo token revoke` need no restart. A token ends 90 days
after it was made, and the list says when.

- Run it again after a change in `go/`, and after re-running `install.sh` with new settings: the
  service holds a copy of the launcher's. `--reload` restarts the launcher only.
- After rotating the launcher's token, or replacing the whole `tls` folder:
  `launchctl kickstart -k gui/$(id -u)/com.matt.rc-https`.
- It listens on every address. `RC_TLS_BIND=<address> ./install.sh --https` limits it to one, and a
  re-run keeps that.
- launchd or systemd restarts it if it dies. If this computer is signed in (`rcgo login`), the
  watchdog asks it once a day after ten, and says so every half hour while there is no answer. At
  other times a hang shows up only as the app's "can't reach" screen. Logs:
  `~/Library/Logs/rc-launcher/rc-https.log` and `.err`.
- On Linux it is the `rc-https.service` user unit: `systemctl --user restart rc-https.service`
  restarts it, `journalctl --user -u rc-https` has its log, and live sessions stay through a
  restart.
- To stop using it on Linux: `systemctl --user disable --now rc-https.service` and delete it
  from `~/.config/systemd/user`. On macOS: `launchctl bootout gui/$(id -u)/com.matt.rc-https`, delete its plist from
  `~/Library/LaunchAgents`. The app has nothing to talk to then. `./uninstall.sh` unloads it with
  the rest and leaves `~/.local/bin/rcgo`.

### Signing a phone in with Google

In the app: check the address and tap **Sign in with Google**, at home and with Tailscale off. After
that the phone works from anywhere for 90 days. In the last 30 of them the app offers **Sign in
again**, which has to be at home too. Pasting a token (`rcgo token new <name>`) stays as the other
way in. The computer has to be set up for it once, as follows.

Google needs a project of type Personal with a Web client and an Android client (`api/login.md`,
"Building it"). Then, on the computer:

```sh
~/.local/bin/rcgo google set --web <id> --android <id> --email <you>@gmail.com --home 192.168.0.0/24 --not-home 192.168.0.1
```

`--home` is where a phone may sign in. `--not-home` takes addresses out of it: the router, when it
stands in for VPN devices, and any machine that is on the network but not in the house. No restart
is needed. The first sign-in from that address fixes the
account. Naming another address ends that: the old account can no longer sign a phone in, but phones
it has signed in work until you revoke them (`rcgo token list`, `rcgo token revoke <id>`). Deleting `~/.config/rc-launcher/google.json` turns it off, and paired phones keep working.

### Signing this computer in, for scripts and Claude sessions

What runs on the computer can use the same API as the phone, with a login of its own:

```sh
~/.local/bin/rcgo login
```

It opens the browser, you pick the account, and `~/.config/rc-launcher/login-token` then holds a
token for 90 days. Signing in again replaces it. The watchdog reminds you 30, 14, 7, 3, 2 and 1
days before it ends, on the last day, and once a day after that. A 401 means the same: sign in
again. Somebody has to be at the computer for it.

It needs a third client in the same Google project, of the type Desktop app. Download its JSON file
when you make it, because Google shows the secret only then. Add `--desktop <that file>` to the
`rcgo google set` line above, with everything else that is on it, and delete the file afterwards.
Later runs of that line keep it. The command asks `127.0.0.1`, so it cannot work with `RC_TLS_BIND`
set to another address. A server from before 2026-12-26 does not know the entry and turns signing in
off when it finds it, for phones too.

A call then looks like this. `api/v1.yaml` has the others.

```sh
rcapi() { curl -sS --cacert ~/.config/rc-launcher/tls/ca.pem -H @<(printf 'Authorization: Bearer %s\n' "$(cat ~/.config/rc-launcher/login-token)") "https://127.0.0.1:8788/api/v1$1" "${@:2}"; }
rcapi /status
rcapi /launch --json '{"project":"myproject"}'
rcapi /stop --json '{"project":"myproject","kind":"launcher"}'
```

That is for zsh and bash. The `<(...)` keeps the token out of the list of running programs.

A launch of a project that is live already starts nothing and says `"changed":false`. A `model` goes
beside `project`, as one of the ids in the status. Python needs `ssl.create_default_context(cafile=…)`
and a build that knows TLS 1.3, which Apple's `/usr/bin/python3` does not.

### A lost phone

A token starts sessions, and a session can do what you can, so whoever has the phone may have left
another way in.

1. `~/.local/bin/rcgo token list`, then `~/.local/bin/rcgo token revoke <id>`. Revoke any other
   token you do not know as well, and the one called `rcgo login on …`: a session can read it, and
   it works from anywhere. `rcgo login` makes a new one.
2. Sign the phone out in your Google account.
3. Close every session.
4. Look for what you did not put there: `~/.ssh/authorized_keys`, `~/Library/LaunchAgents`,
   `crontab -l`, `~/.zshrc`, and the hooks in `~/.claude/settings.json`.

### More project folders from the phone

The app can add and remove project roots, but only the folders right inside those you name here:

```sh
RC_ROOT_PARENTS=~/work ./install.sh && ./install.sh --https
```

Several go with commas or colons, so a path with either in it cannot be named. In the app: settings, Project folders. A folder's subfolders then show up
as `<folder>/<project>`. Removing one only takes it off the list. Name a folder made for projects
and not your home folder: listing it opens every folder in it, and macOS then asks about
Documents and Downloads. Without the setting the app has nothing to offer.

## Daily use

Tap the home-screen icon → type to filter → tap a project → switch to the Claude
app, it's there by name with a green dot. The tapped row shows a spinner until
the session is confirmed up; if it can't start, a toast names why (untrusted
dir, login expired, …) instead of a false "launched". Live projects show a green
dot in the launcher too, refreshed every 5s from `/status`, so a session that
dies on its own clears without a manual reload. Tapping a live row again is a
no-op ("already live"). Rows also show *where* a project is live: **📱** means
the launcher runs it (tmux), **🖥** means a plain desk `claude` is live there
(auto-paired with the app; tapping the row reports it as already live and points to the
✕, it takes nothing over), **📡** means a `claude --remote-control` started outside the
launcher. The **✕** closes a
session where it lives: on a 📱 row it sends claude the double Ctrl-C its TUI needs,
waits for a clean exit, kills the tmux session only as a fallback, and reports "failed"
if the session is somehow still there; on a
🖥 or 📡 row it SIGTERMs that claude gracefully (transcript flushed, relay
archived, thread still resumable). The list is banded Pinned, Live, Recent and All, each
collapsible; Recent leaves out anything already Live, and pins, recents and collapsed
state live in localStorage. The header's "launch on" dropdown picks the model for the next
launch (default Sonnet 5.6, the pin).

To start a brand-new project, type a name that matches nothing: a dashed
**＋ create & start** row appears (or just press Enter). It makes the folder under
`~/projects`, runs `git init`, writes a one-line `CLAUDE.md`, marks the dir
trusted, and launches the RC session — after that it behaves like any other
project. Names must start with a letter or digit, then letters/digits/dash/underscore
(no dot — a dotted
name is an untargetable tmux session; no path
separators), so a typed name can't escape `~/projects`.

The header shows login health. If it reads "logged out", new sessions will fail
until you run `claude /login` on the Mac — the watchdog also fires a notification
when it first detects this, so you usually hear about it before you tap.

Launches and stops are logged with Mountain-Time stamps to `~/Library/Logs/rc-launcher/rc-launcher.log`
(`launch myapp -> launched`), an audit trail of what you started when.

## Resume & idempotent launch

By default every tap **reopens the project's most recent thread** (`claude --continue
--remote-control <proj>`), so the phone lands where you left off — the recent turns are
right there, the full history scrollable above. Same "most recent session for this dir"
rule the VS Code extension uses.

Resume works in **both directions**. Fresh same-dir launches use the local-first
`--remote-control` *flag* form, so desk and phone converge on one thread pool: a thread
started at the desk continues on the phone, and a thread started from the phone continues
at the desk with plain `claude --continue`. One historical exception: sessions born
relay-only under the old `remote-control` *subcommand* form left transcripts neither side
can reopen — those threads remain app-only. A project affected that way self-heals on its
next tap (the launcher detects there's nothing desk-resumable and launches fresh,
flag-form), and is symmetric from then on. Separately, current Claude Code auto-pairs
interactive desk sessions with the phone app — one session, multiple viewers — which is
why a desk session can appear on the phone with no launcher involvement at all.

A tap never starts a second session for a project. Before spawning, `launch()` checks
whether the project already has a live session in any form and, if so, starts nothing and
returns `already` with the kind: `tmux` (a launcher session, a live `has-session` check),
`desk` (a plain desktop claude, VS Code or terminal) or `extrc` (a `claude
--remote-control` started in a terminal). Kinds are matched by the process's working
directory inside the project, so a session on another project is never involved, and the
desk and remote-control scans are forced fresh first so a session that just died can't
refuse a real launch. When a desk and an external session are both live the answer is
`desk`, matching the picker badge. A launch never closes a desktop or external session.
To replace one, stop it and launch again: `/stop` closes a launcher tmux session or an
external RC session, and closes a desktop claude only when asked explicitly (`desk=1`, the
✕ on a 🖥 row). One accepted race: the check-then-spawn window is guarded only for tmux
(the `new-session` name collision), so an external RC or desktop claude that starts inside
it can still end up beside the new session. (This replaced the desk takeover, which
SIGTERMed any desktop claude on the project before a resumed launch; it was retired
2026-09-19 because it could never safely close an external or desktop session in use.)

Every launch passes `--model`, fresh and resume alike: `RC_MODEL` (default
`claude-sonnet-5-6`, Sonnet 5.6) unless the request names another. A resumed thread otherwise keeps the
model it last ran on, and `--model` overrides that (verified 2026-09-19), so without the
pin a session drifts. `/launch?model=` takes (the picker's "launch on" dropdown offers a
subset of these)
`sonnet` (5.6), `opus` (5.6), `haiku` (5.5) and `fable` (5.2), each pinned to an exact ID here, the previous models `sonnet55`, `sonnet5`, `opus55`, `opus5` (the previous Opus), `haiku45` and `fable51` (the previous Haiku and Fable), or one of the full IDs those name; `/create` takes the same `model=`;
only those IDs ever reach the claude argv, and anything else returns `failed` listing the
allowed values before anything spawns. A model requested for an already-live project is
not applied (`already` carries a note); `/stop` then `/launch` to switch. `/status`
reports the pin as `model`, not any running session's model.

A brand-new project (create-and-start) has no thread to continue: the launcher checks
up front (`has_desk_thread` — is there a desk-resumable transcript?) and goes straight
to the fresh flag-form launch, so nothing breaks and no doomed resume attempt is paid.
The exit-1 fallback still exists underneath as a safety net for other startup deaths.

Switches: `RC_RESUME` and `RC_SPAWN` are set at install time (e.g. `RC_RESUME=off
./install.sh`); the launcher's settings link flips fork and worktree at runtime and
persists them to `~/.config/rc-launcher/settings.json` (`RC_LAUNCHER_SETTINGS_FILE`).
- `RC_RESUME` — `continue` (default), `fork` (branch a new thread from the last one,
  leaving the original untouched), or `off` (always start fresh).
- Once a switch has been written from the phone, its off state is the plain default
  (continue / same-dir), so the non-default env values `RC_RESUME=off` and
  `RC_SPAWN=session|worktree` stop being reachable from then on.
- `RC_MODEL` — the pin for launches that name no model. Given at install time it stays in the
  service file; without it the launcher uses its own default, which moves with new models.
  An empty one means no `--model` at all. To go back to the default, delete it from the
  service file and run `./install.sh`.
- A re-run of `./install.sh` keeps these settings, the port, the folders and the binaries as
  the installed service has them, unless you give one again. It writes the service file anew,
  so a variable you added there by hand is lost.

Resume applies to `same-dir` spawn (the default); `RC_SPAWN=worktree`/`session` always
launch fresh, since those modes are isolated by design. The liveness check and the
desk/external ✕ use `ps`/`lsof` and are verified on macOS. A `claude -p` is a script's, not a
session's: it is not badged, blocks no launch and is never closed. On Linux they read
`/proc/<pid>/cwd` instead of `lsof`; `RealScanTest` runs that scan in CI, and the desk ✕ was
checked once by hand in a container (2026-12-21). The external ✕ has not been tried there.

`/status` runs `git status` in every project, and `RC_SNAPSHOT=1` writes a stash there. Neither
runs what a repo's own config names (fsmonitor, hooks, filters). A repo with a filter of its
own, as git-crypt sets up, gets no snapshot, because storing one unfiltered would keep the
plaintext. A repo with a submodule gets none either. This needs git 2.31 or newer. An older one ignores the overrides, so the\nlauncher does not run it: no badges and no snapshots.

Caveat: the launcher refuses to start a second session, but it cannot stop a desk claude
you open by hand afterwards on a project the phone already holds. The opt-in desk-side
guard (below) covers that direction.

### Desk-side shell integration (bash/zsh, opt-in)

The launcher guards the phone→desk direction above; two snippets in this repo cover
the desk side. Both are opt-in — nothing sources them for you:

- **`rc_prompt.zsh`** — a right-prompt tag (`rc:working` / `rc:waiting`) when a
  phone-driven turn is live in the repo you're standing in. `source` it from `~/.zshrc`
  and you're done (it sets `RPROMPT`; fold `$(_rc_prompt)` into yours if you already use
  one). zsh-only (it's a prompt hook).
- **`rc_guard.sh`** — the desk→phone launch guard, sourceable from bash or zsh (the
  logic lives in `rc_guard.py`, plain stdlib Python; the shim just maps its exit code
  to `_RC_GUARD_ARGS`). Without it, typing `claude` in a
  project whose `rc-*` session is live walks into the thread that session is holding
  (`--continue` dies with "No conversation found to continue"; a fresh launch silently
  ignores the running session). With it, the wrapper stops first and offers: **attach**
  to the running tmux session (one conversation, phone and desk both driving it),
  **take over** (close the remote session the way `stop()` does — double Ctrl-C so it
  deregisters from the relay and flushes its transcript — then resume the thread at the
  desk, which takes a wrapper that resumes: with the minimal one below, run
  `claude --continue`), a **separate fresh** session, or quit.

Minimal wiring, if `claude` isn't already a function in your `~/.zshrc` / `~/.bashrc`:

```sh
source /path/to/remoteclaude/rc_guard.sh
claude() {
  _rc_guard "$@" || return
  # $_RC_GUARD_ARGS is "--new" when you chose "separate fresh session" — it is a
  # signal for YOUR resume logic (skip --continue), never an argument to claude.
  command claude "$@"
}
```

If your wrapper auto-resumes (emits `--continue` when a transcript exists), feed
`$_RC_GUARD_ARGS` to that logic so the fresh choice actually skips the resume. The guard
never prompts for scripts/pipes (no tty) or when you already chose a session yourself
(`-c`/`-r`/`-p`/`--new`), and it matches tmux sessions exactly — a live `rc-alpha-sub`
does not count as `rc-alpha`.

## File share

A dedicated drop directory, `~/rc-share` (`RC_SHARE_DIR`), served over HTTP at `/files`
behind the same token as the launcher — browse, download, resumable upload, long-press
delete — and, if you turn on SMB by hand, mountable as a drive on Windows. It is a directory of its own, never `~/projects` or
`$HOME`: the `/files` handler resolves every request with `realpath` and 404s anything
that lands outside `~/rc-share`, including symlinks that point out of it.

- **Sessions copy files there.** Every phone-launched session inherits `RC_SHARE_DIR` in
  its env, so "copy the build output into the rc" resolves to a known path: `cp
  dist/app.zip "$RC_SHARE_DIR/"`. It appears immediately at `/files` and on the SMB
  mount. **Copy, don't symlink** anything you want to see on the web — a symlink pointing
  back into a project resolves outside the share and is refused over HTTP by design (it
  would work over SMB, but not both). See the global CLAUDE.md "rc file share" note.
- **Browse on the Mac.** Tap **files** in the launcher header, or open
  `http://localhost:8787/files`. Folders drill in; files stream (PDFs and images
  preview inline, everything else downloads). Upload with the **+ upload** button
  (multiple files at once); they PUT into the folder you're viewing. **Long-press** a
  file to delete it (asks first). The Android app has its own files screen, over v1.
- **Mount on Windows (optional).** SMB is an optional second door for drive-letter
  workflows — HTTP already does read + upload + delete (realpath-confined; see the
  Upload protocol section). Do not "restore" a read-only HTTP share: uploads are
  load-bearing for the files page. Enable it once: System Settings → General → Sharing → **File Sharing**, add *only*
  `~/rc-share`, protocol SMB, guest off. Two gotchas the Apple docs skip: tick your user
  **On** in *Options* (that stores the SMB password hash — without it auth fails with no
  clear error), and mount by **IP**, not name — the subnet route carries unicast only, so
  `\\<name>`-style resolution doesn't cross it. Then on Windows: `net use Z:
  \\<mac-lan-ip>\rc-share`. It rides the same subnet route as everything else; nothing is
  exposed to the internet and the Mac still runs no Tailscale.

Writes — HTTP upload, local `cp` from sessions, and SMB from Windows — all land in the
same folder. HTTP uploads are token-gated and `realpath`-confined to `~/rc-share` exactly
like reads (one `within_share()` boundary): a filename that resolves outside it is refused.
Uploads are **resumable**: bytes stream into a `.rcpart` temp
(hidden from the listing) and a dropped connection resumes from the last received byte —
the files page `HEAD`s the path for `X-Rc-Have`, then `PUT`s from that offset with `X-Rc-Total`,
and the server renames to the final name once the temp reaches the total. Matters over a
flaky link (Starlink/Tailscale), where restarting an 82 MB upload from zero is painful.

## Upload protocol

The resumable upload is one wire contract implemented three times: the Python server
(`rc_launcher.py` `_upload`/`do_HEAD`), the Go server, and the browser JS on the `/files` page.
Change one, check the other two. The Android app left it on 2026-12-25 for v1's own upload
(`api/v1.yaml`), so app builds before that need it too.

- `PUT /files/<path>` streams the body into a hidden `.rcpart` temp, never the final
  name. Request headers:
  - `X-Rc-Offset` — write position in the temp (default 0); the temp is truncated to
    this offset before writing, so a retried slice overwrites cleanly.
  - `X-Rc-Total` — final file size. Defaults to offset + body length; an explicit value
    `<= 0` (or `< offset`) is rejected 400.
  - `X-Rc-Id` — the client's resume identity for the file (the browser uses
    `size-lastModified`). The temp is keyed by `sha1(id)[:12]`, so a stale partial from
    a *different* file of the same name resolves to a different temp and never merges
    into the new upload.
- `HEAD /files/<path>` (same `X-Rc-Id`) answers `X-Rc-Have`: bytes already held in the
  temp, 0 if none. After finalize it answers the full size for as long as the file it
  became is untouched (until a restart), so a lost final reply costs no re-send. Clients
  probe before and between PUTs and send from that offset. A
  failed probe means *unknown*, not zero — re-probe rather than restart at 0, which
  would truncate the held partial.
- Responses: a PUT that leaves the temp short of the total returns
  `{"ok":true,"done":false,"have":N}`; `{"done":true}` comes only on finalize, when the
  temp reaches `X-Rc-Total` and is `os.replace`d to the final name — atomic, so a
  reader never sees a partial under the real name. If the client's offset is ahead of
  what the server holds, the server answers `409 {"error":"gap","have":N}` and the
  client backs down to `have`.
- A dropped connection keeps the partial on disk for the next resume; only finalize or
  the sweep removes it.
- Single-writer assumption: the temp has no lock. The files page sends one batch at a
  time, one file at a time, with the picker locked while it sends, so a single page never
  overlaps itself. Two clients resuming the same file at once (two tabs, phone and Mac)
  still can: each truncates the temp to its own offset, and the file can finalize with a
  zero gap while reporting done. Known and tracked in TODO.md; a refuse-the-second-writer
  lock was tried and dropped, because a half-open first connection then blocked the
  phone's own resume until the 60 s read timeout.
- Sweep: partials with no writes for 6 h are deleted (an interrupted upload that never
  resumed).

## Verify

1. `cat ~/Library/Logs/rc-launcher/rc-launcher.err` — should be empty; `~/Library/Logs/rc-launcher/rc-launcher.log` shows the
   bind line.
2. Hit the URL from a laptop browser first; the list should render.
3. Tap one project, then `tmux ls` on the Mac — expect `rc-<project>`. Open the
   Claude app → Code → green dot for that name. **This is the one thing worth
   confirming empirically** — that a headless `tmux`-launched RC session
   registers and shows the green dot.
4. After editing any `rc_*.py`: the launcher holds its code in memory, so the edit
   does nothing until the service restarts. Run `./install.sh --reload` (kickstart on
   macOS, `systemctl --user restart` on Linux — no reinstall), then
   `curl -s localhost:8787/version`: the stamp is a hash of the shipped `rc_*.py` and
   changes when the source does, so a matching new stamp confirms the reload took.

## Troubleshooting

- **Edited `rc_*.py` and nothing changed**: the launcher serves its in-memory code
  until restarted. `./install.sh --reload`, then `curl -s localhost:8787/version` — if the
  stamp didn't change, the reload didn't take. (Same for rotating the token.)
- **No green dot / session dies immediately**: the cached login expired. Run
  `~/.local/bin/claude` and `/login` again. RC needs the claude.ai OAuth token;
  API keys don't work. The launcher header and the watchdog both surface this;
  `cat ~/Library/Logs/rc-launcher/rc-healthcheck.log` shows the last few checks (`login=ok build=<stamp> …`).
- **Low-disk or launcher-down alert**: the watchdog also probes free space (alerts under
  5 GiB on the boot volume or `~/rc-share`) and the launcher itself (GETs `/version`,
  alerts if it is wedged or crash-looping) — not just the login.
- **Want the login-lapse alert on your phone, not just the Mac**: the watchdog
  POSTs to `RC_NOTIFY_URL` if set. Pick an [ntfy.sh](https://ntfy.sh) topic,
  subscribe to it in the ntfy app, then re-run `install.sh` with
  `RC_NOTIFY_URL=https://ntfy.sh/your-topic ./install.sh`. Unset, it only does a
  local macOS notification.
- **Launcher 403**: wrong/missing `?token=`. Re-copy from
  `~/.config/rc-launcher/token`.
- **Phone can't reach the URL**: subnet route not approved or "use subnet routes"
  off on the phone — ops-notes side. Test the LAN IP from the Mac itself first.
- **`tmux: command not found` in the err log**: PATH in the plist; confirm
  `/opt/homebrew/bin/tmux` exists.
- **Turn it off when you no longer need it**: `./uninstall.sh`, and switch auto-login
  back off in System Settings.

## Remote re-login (if the claude.ai login lapses while you're away)

You normally won't need this. The OAuth login refreshes itself, has no short
expiry, and survives reboots. It only drops if you `claude logout`, sign in
somewhere that revokes it, change the subscription, or the Mac's clock is wrong.
`claude setup-token` does **not** help — its token is inference-only and can't
open Remote Control sessions, so the only recovery is an interactive `/login`.

The recovery path is SSH from your phone. Remote Login is on, the Mac is
`<mac-lan-ip>`, reachable over the router's Tailscale subnet route:

1. From an SSH client app on the phone (Termius etc.): `ssh <you>@<mac-lan-ip>`.
2. **`security unlock-keychain`** (prompts for your Mac login password). Do this
   first — an SSH session is a separate security context and can't read the GUI
   login keychain where the OAuth token lives, so without it every `claude`
   command reports `loggedIn: false` even when the GUI session is fine. This is
   the easiest step to forget and the one that makes the rest work.
3. `~/.local/bin/claude auth login`, then press `c` to copy the login URL.
4. Open that URL in the phone browser and sign in (**Continue with Google** —
   the provider is handled entirely in the browser; nothing changes CLI-side).
5. The browser shows a **login code** instead of redirecting — expected, the
   Mac's localhost callback isn't reachable from the phone. Copy it.
6. Paste the code into the SSH session, press Enter. The launcher header flips
   back to "login ok".
7. Tap a project in the launcher as usual; it relaunches remote-control per tap.

Sanity check the whole path *before you leave*: SSH in, `security unlock-keychain`,
then `~/.local/bin/claude auth status` — `loggedIn: true` proves it end to end.

Test the phone→SSH hop *before* you leave — the recovery is useless if you can't
get a shell. And don't `claude logout` on the Mac while away: it kills the RC
login, and it's the same lever the stale-ghost note suggests, so skip it remotely.

## Design decisions (don't "helpfully" undo these)

- **One launcher in `~/projects`, on-demand per-project launch** — not one
  always-on RC server per project. With dozens of projects, per-project daemons don't
  scale; a single parent-folder RC server would read files but wouldn't anchor
  any project's `CLAUDE.md`/`.claude/`. The launch-in-root model is the only one
  that preserves full per-project context.
- **`tmux`, not a bare background process** — RC wants a pty and must outlive the
  HTTP request; tmux gives both and lets you `tmux attach -t rc-<proj>` to see
  status/QR.
- **`same-dir` spawn (the RC default)**, not `worktree` — most of these dirs
  aren't git repos, and worktree mode requires git. Set `RC_SPAWN=worktree` at install time (`RC_SPAWN=worktree ./install.sh` writes it
  into the service env) only for repos you want isolated.
- **Mac needs no Tailscale** — reachability rides the router's subnet route. This
  removes the "Tailscale app must auto-start at boot on the Mac" failure mode,
  which matters for the hands-off-after-power scenario.
- **Token in a 0600 file (`~/.config/rc-launcher/token`), nowhere else** — the
  launcher reads it directly; the plist/systemd unit carry no secret (so
  `launchctl print` can't leak it), it never lands in version control, and
  rotation is write-file + kickstart. Do not "helpfully" put it back in the
  service env or a CI secret — removing it from those channels was a deliberate
  remediation (see CHANGELOG 2026-08-16).
- **Remote taps resume the last thread, never open a second session, and pin the model** —
  `claude --model <pin> --continue --remote-control` (flag form; the subcommand can't
  resume, and the flag form doesn't take/need `--spawn` for same-dir) reopens the project's
  most recent thread. If the project is already live in any form (launcher tmux, external
  RC, desktop) the tap starts nothing and reports `already`; replacing one is `/stop` then
  `/launch`, and a launch never closes a desktop session (the old takeover was retired
  2026-09-19: it could not safely kill an external or desktop session in use). Falls back
  to a fresh launch when there's nothing to resume. `RC_RESUME=off` opts out of resume;
  resume is same-dir only. `--model` is always passed because resume otherwise keeps the
  thread's last model.
- **File share is `realpath`-confined to `~/rc-share`; HTTP does read + upload** — `/files`
  browses, downloads, and PUT-uploads into only `~/rc-share`, with one `within_share()`
  boundary so `..` and escaping symlinks are refused on reads *and* writes; the launcher
  token gates it and it never serves `~/projects`. `tests/test_confinement.py` pins this. The Windows drive-mount is Apple's own
  SMB (config, not code, not a dependency), not WebDAV — WebDAV over plain HTTP on Windows
  needs per-client registry edits, caps transfers at 50 MB by default, and sends the
  password in clear text. `tailscale serve` was rejected for the same reason the Mac runs
  no Tailscale: it needs `tailscaled` on the Mac.

## Eval notes (grounded against the real machine)

- `claude remote-control` confirmed in v2.1.169; flags `--name`, `--spawn`
  (`same-dir`/`worktree`/`session`), `--capacity` (default 32), `--permission-mode`
  are real. It is a persistent multi-session server.
- `claude` on the interactive shell is a function alias (`claude-sub`); the real
  binary is `~/.local/bin/claude`. Scripts/agents must use the absolute path.
- Resume verified against v2.1.195: `claude --continue --remote-control <name>` brings the
  RC session up with the project's last thread already loaded (the recent turns replay in
  the session view). The `remote-control` subcommand has no resume flag; the flag form
  doesn't accept `--spawn`/`--capacity` (subcommand-only); `--continue` on a dir with no
  history exits 1 under remote-control (hence the fresh-launch fallback), though it starts
  fresh cleanly under `-p`. Desktop-vs-RC sessions are told apart by exe basename
  (`claude`) + absence of `remote-control` in argv; each is tied to a project by its cwd
  (`lsof -d cwd`).
- Re-checked 2026-09-04 against v2.1.258: `--remote-control [name]` is in `claude --help`;
  the `remote-control` *subcommand* (`--name`/`--spawn`, used only by
  `RC_SPAWN=worktree|session`) no longer appears in the top-level help and was not
  re-exercised — treat those two spawn modes as unverified on current builds.
- Projects live in `~/projects` (dozens of dirs), not `~/code`.
- `tmux` was not installed; `install.sh` adds it.
- `python3` for the agent: `/opt/homebrew/bin/python3`.
