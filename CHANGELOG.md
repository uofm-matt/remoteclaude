# Changelog

Human-facing chronological record; newest first. One entry per change — what and why.

## 2026-12-26

- The app signs in with Google: a button on the pairing screen, and "Sign in again" in the last 30 days or once the token has ended. It takes the place of the old token, so transfers that are under way go on. "Pair again" now ends the phone's token on the computer too. Why: step 2 of `api/login.md`, so that no token has to be made on the computer and pasted.
- CI builds a release APK (`remote-control-apk`) with the same key as before, so it installs over the old one. Why: a debug build lets anyone with the unlocked phone and a cable read the token.
- Google sign-in on the server, after two reviews: a token that is over stays over (it was forgotten after 180 days, and signing in with a 90-day-old one said "works" when it did not); another address in `google.json` means another owner; a file that does not hold up turns the sign-in off; someone who hangs up, or a slow Google, no longer blocks the next sign-in, and neither does a forged one; a change of `google.json` also counts for a sign-in that is under way; a token dated in the future is none. Why: the reviews reproduced each of these, and nothing noticed when 26 of 73 checks were taken out. The new tests cover the ones that matter.
- The server can sign a phone in with Google (`GET`, `POST` and `DELETE /api/v1/pairing`), step 1 of `api/login.md`. The app cannot yet. Why: a token had to be made on the computer and pasted on the phone. It is off until `rcgo google set` has named the two Google clients, the owner's address and the home network, and it takes only that owner, only from there.
- Every device token ends 90 days after it was made, the ones in use as well, and `getStatus` says when in `token_expires_at`. Why: a token copied off a phone worked until somebody noticed.
- `rcgo token revoke` keeps the entry and marks it as ended, and takes the same file lock as the server. Why: a sign-in that was sent again could have brought a revoked phone back, and two writers at once could have lost a revoke.
- Step 0 of `api/login.md` is done: a real Google sign-in on a phone gave every claim the design counts on, `azp` and the nonce among them. Why: the design was to stop here if Google answered otherwise.
- A Google Cloud project of its own for signing in: no billing, no APIs turned on. Why: the user type is set for a whole project and cannot be changed, so it does not share one. The first project, made on the command line, is deleted, because Google's page for type Personal makes its own.
- The web page answers on the computer itself only, in both servers, and the HTTPS port serves the app's API and `/version` and nothing else. Why: one token opens everything on that page, file share included, and it crossed the network in plain HTTP. The app has its own token over HTTPS and can do all the page could. `RC_LAUNCHER_BIND=0.0.0.0 ./install.sh` puts the page back on the network, and a re-run keeps that. `RC_TLS_BIND` is a separate setting, so the first cannot cut the phone off. `install.sh` refuses an IPv6 `RC_LAUNCHER_BIND`, because the Python launcher listens on IPv4 only and would not start.
- The app can close a session that was started some other way (`external`), after asking. Why: only the old web page could, and that page is to stop answering on the network. Before each signal the Go server now compares the process's start time with the one its scan saw, for desk sessions too, because a process id is used again and the wrong process could have been killed. A session the launcher itself started is never closed this way, also when a link makes its folder a second project. The Python launcher still goes by the id alone.
- The app can add and remove project folders (roots): `GET`, `POST` and `DELETE /api/v1/roots`. Why: as above, and nothing could remove one before. `RC_ROOT_PARENTS`, a new setting of `install.sh`, names the parent folders on the computer. The server offers only what is right inside them and takes only what it offered, so a token cannot be used to look around the disk. Without the setting nothing is offered.
- `api/login.md`, a design for signing a phone in with Google instead of pasting a token. Nothing is built. Why: asked for, together with where settings should live. It keeps them on the computer they describe, and says why.

## 2026-12-25

- Bug hunt, the installer and the scripts. The tests for them are in `tests/test_install.py`, `test_hooks.py` and `test_sideload.py`.
  - Sessions no longer get the launcher's own `RC_*` settings. Why: tmux hands every session what the first one was started with, so an `./install.sh` run inside a session took them for the user's choice. It holds once the running tmux server has ended.
  - `./install.sh` refuses an argument it does not know or a second one, a Python older than 3.12, a notification address that is no `http(s)` one, a setting of more than one line, and a port that is no port or belongs to the HTTPS service. Why: a mistyped `--htps` reinstalled the launcher, and the others broke only later, without a word. In a session it ignores that session's `RC_SHARE_DIR`, which is the launcher's and can be an older one.
  - A re-run keeps `RC_MODEL`, looks for tmux again when the stored one is gone, tries again while launchd is still ending the old service, and restarts the service on Linux. Why: it dropped the pin, kept a path that no longer worked, could leave the launcher down, and on Linux went on running the old code.
  - A token file is closed to other users on every run, and Linux values are quoted in the unit. Why: a file written by hand stayed readable, and systemd split a value at a space.
  - `uninstall.sh` goes on after a failure, says what is left and ends with 1. It closes the sessions of the launcher only, its own last, on the tmux server the launcher uses, and waits until launchd has let go. It also says when tmux cannot be asked or a file cannot be deleted. Why: the first failure stopped it with the hook still registered, and one session that could not be closed spared the ones after it.
  - The state hook is found wherever the repo was when it was added, and `~/.claude/settings.json` is replaced in one step. Why: after the repo had moved the old hook stayed beside the new one, a user's own hook in the same entry was removed with ours, and a full disk emptied the file.
  - The watchdog logs a push that fails and low disk space, and looks twice before it calls a login unknown. Why: a push that failed left no trace, and one slow answer set off an alarm.
  - `rc_guard.sh` works when `cd` prints. `sideload.sh` takes builds of `main` only, waits for the run it started, keeps watching after a failed poll or install, never goes back to an older build, and says when the old app cannot be removed. Why: it could install the build of any branch, or the one before.
  - A project folder that is deleted while its session is being started is a failed launch. Why: the request ended without an answer.
  - The launcher starts without asking DNS for the computer's own name. Why: Python's web server does that before it listens, and with DNS slow or down the launcher answered nobody for 10 seconds or more. The first CI run on macOS showed it.
  - CI runs the tests on macOS as well, and `shellcheck` on the scripts. Why: launchd, `lsof`, bash 3.2 and a disk that ignores case are only there.
- Bug hunt, both servers. Each fix has a test that fails without it, and what the two servers share is tested against both (`tests/contract`).
  - A desk session whose prompt mentions `remote-control` or `--rc` counts as a desk session. Why: a plain stop took it for a phone session and killed it. `ps` does not show where a prompt starts, so `claude "a prompt" --rc` counts as a desk session too: the wrong guess that closes nothing.
  - A launch and a stop forget the state a crashed session left behind. Why: its last word went on showing over the next session's for hours.
  - A failed launch says the line `claude` died with beside the guess at the cause. Why: a proxy's `403 unauthorized` read as an expired login and hid the real reason.
  - The resume and confirm dialogs are looked for at the bottom of the screen only. Why: a resumed thread that shows those words was reported as a failed launch, or was sent the dialog's keys.
  - A session whose project folder is gone can be stopped, and is still listed, in v1 as well. Why: it was unreachable from the phone. A tmux session whose name the launcher cannot have given is not listed. Why: that name went into the page as it was.
  - A folder or a program path with a space, a quote or a `#` works in a launch. Why: tmux and its shell took them apart. tmux is now called in the folder instead of being told its name.
  - Folders are kept in the case the disk has. Why: a root typed in another case matched no running session, so a launch started a second one in it. A new project cannot take the name of a root in any case. Why: on a Mac that hid the root.
  - A `roots.json` that does not parse is left alone and adding a root fails. Why: it was overwritten, and the roots it named were lost. An empty file is an empty list, and a linked one stays a link.
  - A named pipe is refused as a root. Why: the request waited forever.
  - A snapshot that git refuses, or does not finish in 30 seconds, is logged, and the launch goes on. Why: the first was silent (a merge that is not resolved or a damaged repository, for two), and the second held a stop as well in the Python server.
  - A linked `~/.claude.json` stays a link. Why: the first launch replaced the link by a copy.
  - An upload whose last step fails gives up its last byte. Why: the client found every byte there and called the file stored. It does not follow a link that took the part's place.
  - A finished upload no longer reloads the files page while a download runs. Why: the reload ended the download.
  - A session that dies while the launcher looks away for a moment is a failed launch. Why: its dead window counted as a live session from then on.
- Bug hunt, Python launcher: a folder with an impossible date lists, a failed snapshot is not reported as made, two first launches both keep their trust flag, a burst of connections is not refused, a new project shows its branch at once, a `~/.claude.json` that cannot be rewritten no longer fails the launch, a command that exits at once leaves its last line to read (the Go server had this fix already), a pull to refresh asks first during a download as it does during an upload, and `/version` changes with the page scripts too. Why: each lost something without saying so.
- Bug hunt, Go server.
  - A client that stops sending or taking is dropped after a minute without progress, also when it asks only for answers without a body. Why: each one held its connection for good, with no token needed.
  - The old `/launch`, `/stop` and `/create` take the same turns as v1. Why: a stop during a launch answered "stopped" and left the session running.
  - `/version` is the build that runs, also after an install has replaced the file. `rcgo token` and `rcgo cert` no longer sweep the share. An empty `RC_TMUX_BIN` means `tmux`. A share folder behind a link, or a link to one, may be made after the start. A state folder may have any name. A path too long for the disk is refused before the upload and not after it. A new project shows its branch at once. A date past the year 9999 is not sent, because it breaks the format the API promises.
- The Android app is native. Projects, sessions, settings and files are Compose screens on the v1 API, uploads and downloads run in one background queue, and the web view is gone. Why: transfers had to survive leaving the app, and a device token that starts sessions belongs in an app that speaks only HTTPS. Pairing takes the address and a token from `rcgo token new`, kept encrypted by the phone's Keystore; the launcher's own token, which the web view kept in its address and cookie, is deleted from the phone at the first start. Lost on the phone, because v1 leaves them out on purpose: adding a project root and closing `external` sessions.
- Android: plain HTTP is off in every build, and TLS comes from the Conscrypt in the app. Why: Android's own TLS offered only X25519 to our server, and this one agrees on the post-quantum X25519MLKEM768.
- Android CI runs the whole app on an emulator (Android 10 and 16) against a real Go server and keeps pictures of the screens. Why: there is no Android toolchain on the Mac, and nothing had ever driven the app before it reached a phone.
- Android: the app gets a client for the v1 API (`Server.kt`), with types generated from `api/v1.yaml` at build time, tested in CI against a real Go server. Nothing in the app uses it yet. Why: the app is moving from a web view to native screens, and types made from the document cannot drift from it. The requests are written by hand. The generated ones were tried first, and a fresh reviewer showed that they crash on a 200 without a body, lose the status of a redirect, and cannot be cancelled while an answer is being read (28 seconds late).
- Android: Gradle 9.9.4, Android plugin 9.5, Kotlin 2.4 and SDK 37 for building; the app still targets 34. Why: the libraries need them. Targeting 35 or later would cap background transfers at 6 hours a day, and 37 asks before the app may reach the local network. Every library and plugin is pinned by checksum in `gradle/verification-metadata.xml`.

## 2026-12-24

- `./install.sh --https` runs the Go server as its own LaunchAgent (`com.matt.rc-https`, HTTPS on 8788) beside the Python launcher. Why: the Android app now uses the `https://` address, and a server started by hand would leave it without one after a restart. The service gets a copy of the launcher's installed settings with its own ports, so the two agree and the launcher is never touched. It also opens plain 8789, which gives away nothing that 8787 does not. `uninstall.sh` unloads it. Linux has no unit yet, and the watchdog does not check it.
- The Go server drops `RC_LAUNCHER_PORT` and `RC_TLS_PORT` from its environment once it has read them. Why: the first session starts the tmux server and every later one inherits what that saw, so an `./install.sh` run in a session would have taken 8789 for the caller's choice and moved the launcher off 8787.
- `./install.sh --https` refuses a certificate that is empty or expired and a launcher that sits on one of its ports, and tries again while launchd is still ending the old service. Why: each of those ended with HTTPS down and the script saying "loaded". `uninstall.sh` now says that the CA key and the device tokens stay.
- The Go server does HTTPS itself, and v1 answers nowhere else. Why: a device token never expires and starts sessions that run code, so it must not cross the network in the clear, and the computer runs no VPN client that could end TLS for it. `rcgo cert HOST...` (`go/cert.go`) makes a private CA once and an 800-day server certificate (both P-384 with SHA-384, chosen over P-256 while no device had the CA yet), which the server re-reads on every handshake, so a renewal needs no restart. The CA is limited to TLS servers at the hosts it was made with and names under them: OpenSSL and macOS both refuse a certificate for another site signed by it. It listens on port 8788 beside the plain one, TLS 1.3 and HTTP/1.1 only; HTTP/2 is off because the contract suite does not speak it. Over plain HTTP every v1 path is a 403, and the old routes are unchanged on both ports. The v1 suite now runs over verified TLS, with a `Transport` class for these rules. A server named in `RC_CONTRACT_CMD` can no longer skip that suite, because two versions of a rule that asked the server whether it had v1 let a broken one skip its own test. With a certificate that cannot be used, or its port taken, the server does not start: running on without HTTPS would look like a network fault to the phone. Review: a fresh reviewer (14 leads) and a four-model panel (20 leads). Fixed, with tests: a URL, `host:port` or CIDR was taken as a host name and reported as success; a refused first run left a CA behind that made the corrected command fail; a resumed TLS session skipped the certificate; a renewal between two reads of `server.pem` could pair the old certificate with the new key; the suite's stand-in certificate could not be made with macOS's own openssl. Left: the CA also covers names under its hosts, which X.509 cannot rule out; two `rcgo cert` runs at the same instant can clash (hand-run, rare); the launcher cookie of the old routes is not marked `Secure`, because the plain port still needs it. `api/README.md` decisions 1, 2 and half of 9 are settled.
- Android builds can trust the private CA: the repo variable `RC_CA_PEM` (the public certificate) is baked in as the only CA the app trusts for HTTPS. Why: Android ignores a CA the build does not name. A build without the variable is as before, and plain HTTP still works for the Python launcher. Only the one certificate parsed out of the variable goes in, so a second CA or a key cannot ride along, and CI checks the finished APK.

- Go server: a launched command that exits at once (a login failure, an untrusted folder) now leaves its dead pane to read. `remain-on-exit` is set in the same tmux call that creates the session instead of a moment later, so on a fast Linux machine the session could vanish first and the answer said "exited immediately" instead of what the command printed. Found by the v1 suite's first CI run on Linux (the same race is in the Python launcher's `spawn`, not fixed here).
- The Go server answers `api/v1.yaml` under `/api/v1` (`go/v1*.go`, `go/devices.go`): status, launch, stop, create project, settings, folder, download, delete and the resumable upload, with device tokens in `Authorization: Bearer` (a hash of each in `devices.json`, made and revoked with `rcgo token new|list|revoke`) and every failure a Problem. Why: step 3 of the plan to move the phone to an API app; nothing uses it yet and the old routes are untouched. A new contract suite, `tests/contract/test_v1.py` (82 tests, written from the yaml alone), passes against it, and CI runs it. Review: a fresh reviewer and a four-model panel (all four answered, 26 leads). Fixed, each with a test that failed first or a mutation that fails it: a `Content-Length` near 2^63 wrapped the "past size_bytes" check and let a PUT grow a partial without bound; body member names matched case-insensitively and a repeated name took the last; a query with a bad pair (`path=a&path=%ZZ`) was read as only the good one; a failed body read ended as an empty 200; probing a finished upload could answer 507 when the disk was nearly full; a slow process scan made every session look gone for one poll (status now keeps the last good answer of each slow part). Left, and why: a disk can still be filled by many parallel uploads to different paths (the same trust as the old routes: a token holder can already write there); a link swapped in between the check and the open (needs a writer in the share, same as the old routes); `devices.json` is rewritten without a lock, so two `rcgo token` commands at the same instant can lose one (hand-run, rare); Go sends `100 Continue` itself where the spec says it never does (harmless); partials are swept after 6 hours idle, the spec's 7-day drop is not separate; partials are capped at 64 GiB in all.
- Model handling moves to the current models, in both servers: the default pin `RC_MODEL` is `claude-sonnet-5-6`, and `sonnet`, `opus`, `haiku`, `fable` now pin exact IDs (`claude-sonnet-5-6`, `claude-opus-5-6`, `claude-haiku-5-5`, `claude-fable-5-2`) instead of passing the bare name to the claude CLI. Why: the CLI's own alias still gave Sonnet 5.5 after 5.6 shipped, so `model=sonnet` launched the old model. Each ID was checked with `claude -p --model <id>` (modelUsage named the same ID). `sonnet55`, `sonnet5`, `opus55`, `opus5`, `haiku45` and `fable51` still work. The phone picker (and its Go copy) now lists Sonnet 5.6 (default), Sonnet 5.5, Opus 5.6, Opus 5.5, Haiku 5.5 and Fable 5.2. README and RUNBOOK updated; tests follow the new IDs. The running launcher needs a restart to pick this up.
- v1 draft drops `/roots` and `external` as a stop kind (`api/v1.yaml`, `api/README.md` decisions 7 and 8). Why: `/roots` let a token holder probe any readable directory and nothing removes a root; stopping `external` kills a process found by scan, and a reused process id could be killed. Sessions of kind `external` are still listed.

## 2026-12-23

- `go/` is a second implementation of the launcher's HTTP surface in Go (standard library only), held to the same contract tests as the Python server: all 56 pass, three runs in a row, and its `/status` matched the live Python launcher's on every member. Why: the Python server is the one that runs today; a Go server is the next step toward a signed, API-driven phone app and a single binary on Linux. Nothing uses it yet: it listens only when started by hand, on its own port. The two page files in `go/assets/` are generated from the Python templates by `go/gen_assets.py` and `go/gen_page_asset.py`; CI has a Go job that checks formatting, runs the contract suite against the binary and fails if the assets are stale.
- Three launcher fixes that the v1 draft needs and that are bugs today anyway. A state file or a `claude auth status` answer that is valid JSON but not an object no longer makes `/status` and the page answer 500; it is skipped, or reads as `unknown`. A download opens the file first, takes its size from the open file and sends exactly that many bytes (closing the connection if the file shrank), and a file that cannot be opened answers 404; before, it was a 200 with a length and no body, and a growing file was sent longer than its length. Two launch taps for one project take turns, so the second answers `already`; before, the loser got "tmux new-session failed". Each has a test that failed first. `api/current.yaml` and `api/README.md` are updated to match.
- `/addroot` refuses any directory that overlaps the file share (the share itself, a folder inside it, or a parent of it). Why: the share is writable with the token, so a root inside it listed uploaded folders as projects, and the status poll runs `git` in each project. A `.git/config` uploaded there could therefore run a command. The check compares file identity, so a differently cased path on the Mac's case-insensitive disk is caught too (the same gap existed for the projects folder). Found while testing the contract suite; the real share held no `.git` folder and no extra roots, so nothing was exposed.

## 2026-12-22

- 2026-12-22: `api/` holds the launcher's HTTP contract, and `tests/contract` holds a running
  server to it. Why: a native app and a possible Go server both need today's behavior written
  down and provable. `current.yaml` describes the routes as they are; `v1.yaml` is a draft for
  the app, which no server answers yet. The tests talk HTTP only, so `RC_CONTRACT_CMD` can name
  any server. They pass on macOS and on Ubuntu 24.04, and each of 70 deliberately broken
  copies of the launcher fails at least one test. Five reviewers (spec against code, the
  tests, the v1 draft) found about 40 gaps, which are folded into both documents and the tests.
  No launcher code changed.
- 2026-12-22: CI runs Python 3.14, not 3.13. Why: the launcher runs on 3.14, and nothing else
  used 3.13. No older version is tested now, so a host with one needs 3.14 before the launcher
  can move there.
- 2026-12-21: The light/dark slider works. Why: it shipped dead on 2026-12-20. The head script
  and the slider were both `id=theme`, so the code attached to the script. The script is now
  `id=themejs`, and a test refuses a repeated id on either page.
- 2026-12-21: A cold page load waits for less. Why: it ran a login check, two process scans and
  one `git status` per project in turn, about 0.8 s. Directories outside any repo no longer fork
  git (59 of 127). Both session badges and the launch check share one cached scan of two `ps`
  and one `lsof`, where each badge had run up to three commands per process; what a ✕ kills is
  still looked up afresh. Login, scan and git now run together. The scan skips the launcher's
  own `claude auth status`, which could badge this project as a desk session.
  A test now runs the scan against real processes, on Linux in CI as well as here.
- 2026-12-21: Replies on a reused connection no longer wait about 41 ms. Why: headers and body
  are separate writes, and Nagle held the second for the client's delayed ACK. TCP_NODELAY is
  set on the listening socket, because macOS refuses it on a connection already hung up.
- 2026-12-21: A phone that drops an idle connection is no longer logged as `/status 500` with a
  traceback. Why: all 21 such lines since 2026-12-16 were this, and no request had failed.
- 2026-12-21: Bigger tap areas for the header links and the ✕, and "+ root" stays on one line.
  Why: they were as small as 35x13 px, against Android's 48. The ✕ grew only into the row's
  edge, not toward the project name, since it closes a session without asking.
- 2026-12-20: tests/test_install.py drops inherited `RC_*` variables from the environment it hands install.sh. Why: run from a session the launcher started (which exports `RC_CLAUDE_BIN`, `RC_SNAPSHOT` and the rest), install.sh kept those values and the rerun test failed; CI has none of them, so it only broke local runs.
- 2026-12-20: Light/dark slider in the launcher's settings panel (Light, Auto, Dark). Why: the
  pages followed only the phone's setting, so there was no way to run the launcher dark on a
  light phone or the reverse. The choice is saved in the browser's localStorage and applied from
  `<head>` on both the launcher and the files page, so a forced theme never flashes the other
  one. Auto (the default, no saved value) still follows the OS. Logic is in `rc_theme.js`.
- 2026-12-17: Android uploads keep going when you leave the app. Why: the files page sent files
  from inside the WebView, so switching apps or locking the screen stalled them, and the share
  sheet ran on a thread in a dialog Android could kill. A new foreground service (`UploadService`,
  with `UploadQueue` and `UploadWorker`) now sends both: the files-page picker and the share
  sheet hand it the files, it resumes with the same offset/id logic as before, and a progress
  notification (with Cancel) stays up. The page shows the service's progress through
  `rcNativeUpload` and reloads the listing when a batch that stored something finishes. Browsers
  are unchanged. Needs the notification permission on Android 13+ (asked once; a refusal only
  hides the notification). Not yet checked on a device.
- 2026-12-16: The Android app has a visible version. Why: two builds could not be told apart on
  the phone. versionName is now `<build>-<commit>` (the CI run number, then the short SHA). It
  shows in the launcher page's settings panel next to the launcher's own build stamp (the app
  sends it in its user agent), on the app's "can't reach" screen, and in Android's App info.
- 2026-12-16: Android app fixes (bug hunt android-1 to android-8, frontend-6). Why: a blob: link
  reached DownloadManager and killed the app (non-http links are now refused with a toast, and
  enqueue is guarded); downloads were saved under a name guessed from the Content-Type, so
  .tar.gz became .tar (the URL's last segment is used); any HTTP error drew "Can't reach Remote
  Control" and a resume redrew it (only 401 and 403 do, and a resume reloads the launcher URL);
  a long-press that pinned a project also opened the token dialog (it opens from the error
  screen only, and the page cancels the press on touchcancel); a resume reloaded the files page
  mid-upload (it asks `rcBusy()` first). Share uploads: one writer per file per process, Back
  cancels, the worker has a top-level catch and guarded provider queries, an unknown-size
  upload needs `"done":true`, and the stored name is the base name only. sideload.sh fails when
  the install fails and prints the installed build; CI stamps versionCode with the run number
  and versionName with the commit, shown in the token dialog. Device checks still to do.
- 2026-12-16: Requests that raised out of a handler now get an answer (rest of bug hunt http-5 and
  sessions-5). Why: an absolute-form target such as `http://[` made urlsplit raise before the
  token check, and a non-ASCII digit in Content-Length or X-Rc-Offset passed `isdigit()` and then
  failed `int()`; both dropped the connection with a traceback. New `rc_http.py` answers 400 to
  a target that does not parse, parses the three numeric headers in one place (ASCII digits, 19
  at most), and is the per-request boundary: any other exception is a 500, a traceback on
  stderr and an audit line. `create()` and `snapshot()` no longer raise when git is missing,
  as their docstrings already said.
  Panel (gpt-5.6-sol, grok-4.6, gemini-3.1-pro, plus a Claude reviewer) corrected the first cut:
  a ConnectionError raised by a route was passed off as a client hang-up (now only after the
  reply has reached the wire), a failing log write could cost the 500 (the reply goes first),
  headers queued but not flushed counted as answered, snapshot() swallowed a full disk (only a
  missing git is skipped now), and 19 digits can overflow a 64-bit offset (the cap is 18). Not
  taken: an unparseable target with `Expect: 100-continue` gets a 100 before its 400.
- 2026-12-16: install, uninstall and guard fixes (bug hunt ops-2, ops-3, ops-4, ops-7, ops-8, shim
  half of ops-6). Why: install.sh assigned bash's read-only GROUPS array, so RC_PROJECT_GROUPS
  was never honoured; a re-run reset every setting it was not re-exported (it now keeps the
  installed values) and an `&` or `<` in a value made an invalid plist after the old agents were
  booted out (values are XML-escaped and `plutil -lint` runs first); LaunchAgent logs moved from
  /tmp, where macOS cleans them out from under the running launcher, to
  ~/Library/Logs/rc-launcher/; uninstall.sh died before removing the hook when no rc-* session
  existed; the systemd unit gets KillMode=process so a restart keeps the tmux server (Linux only,
  not run on this Mac); the guard shim read python's own exit 2 as "fresh", so FRESH is now 10.
  tests/test_install.py runs both scripts against a throwaway HOME with stubbed launchctl.
  Panel (gpt-5.6-sol, grok-4.6, gemini-3.1-pro, plus a Claude reviewer) found five real defects in
  the first cut: the plists were overwritten before the lint (now written to .new, linted, then
  moved), uninstall still aborted when tmux exits 1 for no server (the test stub had hidden it),
  RC_CLAUDE_BIN and RC_TMUX_BIN were not kept, an explicitly empty value could not clear a kept
  one, and a pre-fix install's numeric RC_PROJECT_GROUPS (a gid) would have been kept forever.
- 2026-12-16: Status correctness (bug hunt sessions-2, sessions-3, ops-5, http-3, frontend-5, half
  of sessions-5). Why: the TTL cache read a cached None as a miss, so every non-repo project
  forked git on each 5 s poll; a branch name that is not UTF-8 raised out of /status and the page
  for every project (git output now decodes with replacement); SubagentStop and a compact's
  SessionStart painted a running turn idle, so the hook leaves the state alone for them (only
  Stop ends a turn); the page counted a 404 reply with no `status` as a launch or a close, and
  rebuilt and re-sorted its rows on every poll, even under a finger, so a tap could hit another
  project. tests/test_launcher_page.py runs the page script under node for the last two.
  Panel (gpt-5.6-sol, grok-4.6, gemini-3.1-pro) found the unchanged-poll shortcut could hide a
  launch the server never confirmed, and that one lifted finger of two ended the touch guard; a
  user action now clears the shortcut, touches are counted, and the guard expires after 8 s if a
  touchend never comes. One Claude lead refuted: only the hook reads EVENT_STATE.
- 2026-12-16: Share hardening (bug hunt share-2, share-4, share-5, share-6, share-8, frontend-3,
  sessions-6, http-7, part of http-5). Why: an uploaded .html or .svg ran script in the
  launcher's own origin, where it could read cookie-authenticated routes, so files now carry
  `nosniff` and HTML, SVG and XML a `sandbox allow-scripts` CSP (opaque origin); pages send
  `Referrer-Policy: no-referrer` and the files page drops `?token=` from its address. A symlink
  in the temp slot is refused, `;` stays in a file name (urlsplit), one broken cookie no longer
  hides the token, a non-ASCII token is a 403 instead of a handler crash, control characters in
  a name are escaped in the audit log, NAME_RE rejects a trailing newline, a refused HEAD sends
  no body that would corrupt the next request, and /create and /addroot answer `failed` on an
  OS error. Not yet: http-5's malformed-target 400 and a per-request 500 boundary.
  Panel (gpt-5.6-sol, grok-4.6, gemini-3.1-pro) found the CSP was keyed on a short extension
  list, so .xht and .svgz escaped it; it now keys on the Content-Type sent. Also taken from it:
  C1 control characters are escaped in the log, the temp is opened with O_NOFOLLOW (the islink
  check alone raced), and NAME_RE keeps its `^` (the swap to `\Z` had dropped it).
- 2026-12-16: Uploads report what was stored (bug hunt share-1, share-3, android-1 stopgap). The
  files page counts a slice only when the reply says it arrived; HEAD reads a finished upload as
  complete while the file is untouched; names over 235 bytes are refused at pick; a WebView
  without the app's UA tag navigates to a file instead of being handed a blob: link. Why: a
  disk-full or stalled PUT answers 200 and the page reloaded as success with nothing saved; a lost
  final reply re-sent the whole file; an app build older than the tag probably dies on blob:.
  Panel (gpt-5.6-sol, grok-4.6, gemini-3.1-pro) found the finished-upload record unbounded, so it
  is now one entry per target, capped at 256, and checked against size and mtime (a same-size
  overwrite with a restored mtime is not detectable from metadata, and an inode check failed on
  Linux CI, where an unlinked inode is reused at once); a temp that exists, even empty, outranks it. Two Claude leads were refuted: the page
  never PUTs at offset == total, and the temp suffix is 20 bytes whatever the id.
- 2026-12-16: The watchdog's macOS notification passes its title and message to osascript as
  arguments, and logs a failed send (bug hunt ops-1). Why: it built the script with Python repr,
  whose single quotes AppleScript rejects, so no banner had ever appeared.
- 2026-12-16: tmux pane and window commands now target `=name:` (bug hunt sessions-1). Why:
  tmux reads `=` only in a target's session part for send-keys, capture-pane, set-option and
  list-panes, so since 3256853 no stop ever sent Ctrl-C (every one waited 5 s and killed), a
  startup death always read "exited immediately", the resume prompt was never answered, and a
  dead launch could pass as "launched" on a longer-named sibling. death_reason also reads
  scrollback, because tmux's "Pane is dead" line scrolls a one-line error off the screen.
  tests/test_tmux_real.py drives a real tmux on a private socket; CI installs tmux for it.
- 2026-12-16: Recorded the bug hunt's 35 open findings in TODO.md and its one refuted claim in
  .claude/refutations.md. Why: the report lives in an untracked folder.
- 2026-11-15: Files-page upload queue fixed, after the gate on e1b2767...main. One batch runs at a
  time: the picker is locked and the queue hidden while it sends, a second tap does nothing, a
  throw fails the rest of the batch instead of wedging the page, a stray pick is kept behind the
  failures instead of being reloaded away, and pull-to-refresh asks before stopping an upload. A
  delete is refused while a batch sends, checks the server's answer (a refused delete keeps its
  row), and never reloads away a queue. One queue entry per name, folded the way the share's case-insensitive disk
  folds it: a re-pick replaces the queued copy and says so, a name that is sending is refused, and
  so is an empty file. Why: a second tap ran two PUT loops on one file and the server finalized it
  with a 131,072-byte zero gap while reporting done (reproduced against the real handler); late
  picks were silently lost; a same-name file overwrote the first; an empty file stuck in the
  queue. tests/test_files_queue.py drives the real page script under node
  (tests/js/files_page_driver.cjs); 7 of its 10 tests fail on the old page, and it kills 19
  planted mutants. Not fixed: two clients resuming one file at once can still corrupt it on the
  server (RUNBOOK, TODO.md); the `_drain_body` docstring that said they could not is corrected.
  The Android app's reload on every resume (MainActivity.onResume) still drops a batch; the
  partial survives, so re-picking resumes it.
- 2026-11-15: `/create` takes `model=` like `/launch` and the page's create-and-start sends the
  picker's choice; an unknown model is refused before anything is made, and an existing project
  carries a "model not applied" note as `/launch`'s already does. `haiku45` and `fable51`
  pin the previous Haiku and Fable, so every family keeps its older model reachable. The refusal
  now lists the full IDs it accepts instead of promising "(or full IDs)". Why: a new project
  always started on the pin whatever the picker said, and 05dbd86 dropped the Haiku 4.5 and
  Fable 5.1 pins while keeping Sonnet's and Opus's. Both pinned IDs answered a real call
  (modelUsage) before being added.
- 2026-11-15: Launcher family aliases `sonnet`, `opus`, `haiku` and `fable` now pass the bare name to the
  claude CLI, so the CLI's own alias picks the newest model in that family and the table needs no
  bump when one ships. Pinned aliases remain for exact versions: `sonnet55`, `sonnet5`, `opus55`, `opus5`
  (plus full IDs from the table). A session was launched on Opus 5 when 5.5 was wanted because
  `opus` was a hand-kept map to claude-opus-5, and haiku/fable were also stale (4.5, 5.1 against
  5.5, 5.2). Checked 2026-11-15 with `claude --model <family> -p`: opus -> claude-opus-5-5,
  sonnet -> claude-sonnet-5-5, haiku -> claude-haiku-5-5, fable -> claude-fable-5-2 (self-reported).
  The default pin RC_MODEL stays an explicit full ID. Picker labels now read "(latest)". Tradeoff:
  the CLI alias moves with the claude binary, and a resumed thread can land on a newer model.
  Loads only after the LaunchAgent restarts (rc_settings and rc_page are held in memory).

- 2026-10-06: Files page queues picks instead of uploading on the first selection. "+ add files"
  can be tapped repeatedly (the Android picker returns after every selection and cannot span
  visits); picks accumulate, deduped by name, size and mtime, behind an "upload N (size)" and a
  "clear" button. Failed files stay queued for retry. Page-only change, no APK rebuild; the
  label text moved into a span because writing progress into the label's textContent used to
  delete the file input. Not tried on a phone: queued File objects need to stay readable after
  the picker closes in the WebView.

- 2026-09-30: Pin moves from Sonnet 5 to Sonnet 5.5 (`claude-sonnet-5-5`), at Matt's request
  after the release. `RC_MODEL` now defaults to it, the `?model=` alias `sonnet` (and a new
  `sonnet55`) resolves to it, and `sonnet5` keeps the previous model reachable; the picker's
  default option reads "Sonnet 5.5" and gains a "Sonnet 5" entry. Checked before the change:
  the installed claude (2.1.285) knows the ID, a real `claude -p --model claude-sonnet-5-5`
  call was served by `claude-sonnet-5-5` (modelUsage), and the pricing page lists Sonnet 5.5
  at the same $2/$10 as Sonnet 5 with the 1M window. Effect on running sessions: none until
  they are stopped and relaunched (a live session's model is never changed, and threads that
  resume keep the pin passed at launch). Needs the launcher reload to take effect; an
  operator-set `RC_MODEL` still wins. The global CLAUDE.md text that says launched sessions
  are pinned to Sonnet 5 is now stale (home-ops owns it).

- 2026-09-28: Docs follow-ups from the README pass, docs only (no launcher code, config or
  service change). RUNBOOK.md: rewrote "Resume & takeover" as "Resume & idempotent launch"
  (a live session in any form returns `already`, nothing is closed, replace with `/stop`
  then `/launch`; the `--model` pin and the `?model=` allowlist), replaced the `RC_TAKEOVER`
  bullet with a note that it is retired, added the phone settings file and the fork/worktree
  reachability caveat, reworded the Linux note to cover the liveness check and the ✕, dropped
  the VS Code reattach caveat that only made sense for takeover, fixed Daily use (a 🖥 tap no
  longer "takes it over", added 📡, the bands and the model dropdown), the module map
  (`rc_settings.py` row, `rc_desk` also covers external RC, `rc_sessions` imports), and the
  Design decisions bullet. MIGRATION-to-devbox.md (local, gitignored, so not in the commit):
  the templated-env list wrongly included `RC_LAUNCHER_TOKEN` (the token is read from its
  0600 file) and `RC_TAKEOVER`; corrected, and the cutover note now says idempotency, not
  takeover. README: removed the temporary note about the stale docs and linked the renamed
  RUNBOOK section. Added CLAUDE.md with a "Compact instructions" section, per the home-ops
  2026-09-20 notice, so a lower auto-compact window keeps what only lives in the
  conversation. Still stale, left alone on instruction: `install.sh` still writes
  `RC_TAKEOVER` into the plist/unit and prints "disable with RC_TAKEOVER=0" (inert, nothing
  reads it), and `docs/launcher.png` (2026-07-17) predates the bands, badges and model
  dropdown. MIGRATION-to-devbox.md's "Required code change" section still describes the
  bucketed-layout work as pending though `RC_PROJECT_GROUPS` shipped (its own header says
  line numbers are stale; not rewritten).

- 2026-09-28: README verification pass (12 source commits since 2026-09-13), docs only.
  Fixed: the launch paragraph still said every tap "closes any desktop session" and is
  toggled by `RC_TAKEOVER`; launch has been idempotent since 2026-09-19 and `RC_TAKEOVER`
  is no longer read anywhere in `rc_*.py`. It now describes the idempotent launch and the
  `--model` pin. Also fixed the Android paragraph's "zero server changes" (the files page
  has a user-agent branch for the wrapper's DownloadManager). Added what shipped without
  the README: a Session API table (`/launch` with `model=`, `/stop`, `/status`, `/create`,
  `/settings`, `/addroot`, `/version`), the picker's bands, badges, settings switches and
  **+ root** link, and an `rc_settings.py` row in the module table.

- 2026-09-19: Fix a Linux-only flaky-CI bug in RouteTest — its setUp mocked subprocess but,
  unlike MockedToolsCase, never forced `os.path.islink` to False, so desk detection read the
  runner's real `/proc/<pid>/cwd` whenever the test's fake pid (321) collided with a live
  process, and the desk/stop route tests failed with the wrong status. macOS has no `/proc`,
  which is why it never reproduced locally. Added the same `islink=False` guard to
  RouteTest.setUp. Test-only; surfaced by the per-launch-model push turning CI red.

- 2026-09-19: Per-launch model selection. `/launch?model=<alias|full-id>` picks the model
  for that one session; the picker now has a model dropdown (defaulting to Sonnet 5, i.e. the
  pin). Aliases (`sonnet|opus|haiku|fable`) map to full IDs, and only allowlisted full IDs
  ever reach the claude argv — an unrecognized value is rejected with `{"status":"failed",
  "reason":"unknown model '<x>'; allowed: ... (or full IDs)"}` before anything spawns, so a
  request string is never passed through as free text. Omitting `model` (or the picker's
  default) keeps the operator pin (`RC_MODEL`, default `claude-sonnet-5`). Because a live
  session's model can't be changed underneath it, an `"already"` answer that carried a
  `model` adds `note: "model not applied; /stop then /launch to switch"`. The chosen model is
  threaded through `launch`/`launch_cmd`/`fresh_cmd` as `--model` on every form (fresh and
  resume). Per-session model reporting in `/status` was deferred.

- 2026-09-19: Idempotent-/launch review follow-ups (no behavior change). Fixed a stale
  rc_page comment that still described the old desk takeover (a tap now returns
  "already (desk)", not a takeover), and removed a dead `j.launch==='already'` branch in
  createProj — a just-created project is never already-live, so launch there only ever
  returns launched/failed.

- 2026-09-19: `/launch` is idempotent — a project never gets a second session. If one is
  already live in any form — a launcher tmux session, an external `claude --remote-control`
  started outside the launcher, or a desktop claude — `/launch` returns `{"status":"already",
  "kind":"tmux|extrc|desk"}` and starts nothing; the caller uses that session, or `/stop`
  then `/launch` to replace it. This reverses the 2026-09-13 takeover (a live session is now
  kept, not reaped) per Matt's "never open two of the same": takeover could never safely kill
  an external or desktop session (Matt's own terminal tabs), and idempotency prevents the
  duplicate `/launch` used to start beside a terminal/desktop session. Liveness is matched to
  a project by the process's working directory; the tmux check is live and the desk/RC scans
  are force-freshed before the check so a session that died within the poll window can't
  linger in the cache and refuse a real launch. The picker turns "already (desk)" into a
  stop-first prompt rather than a bare failure. Removed: the tmux-reap and desk-takeover from
  `launch()` (the `takeover()` helper stays for the desk ✕). KNOWN ACCEPTED RACE: the
  liveness check → spawn window is guarded only for tmux (the `new-session` name-collision
  check); an external RC or desktop claude that starts in that window can still slip past
  into a second session beside it — accepted, launches are infrequent taps.

- 2026-09-19: Every launched session is pinned to a model — `--model $RC_MODEL` (default
  `claude-sonnet-5`) on every launch form: the same-dir fresh flag form, the resume
  (`--continue`) form, and the worktree/session subcommand form (as a global flag before the
  subcommand). Matt wants launcher sessions on Sonnet 5 100% of the time. This matters on
  resume specifically: a resumed thread otherwise keeps whatever model it last ran on
  (verified live 2026-09-19 — two resumed sessions came up on Opus 5 while the settings
  default was `sonnet`), and `claude --continue --model X` was confirmed to override that
  (fresh run recorded claude-sonnet-5, the resumed run with `--model claude-opus-4-8`
  recorded opus-4-8). `RC_MODEL` lives in rc_settings; `/status` and the picker header show
  the pinned model (the config value, not a per-session transcript read).

- 2026-09-14: Plain `/stop` now closes a project's Remote Control session however it was
  started — a launcher tmux session (graceful double-SIGINT) or, failing that, an external
  `claude --remote-control` started outside the launcher (SIGTERM/SIGKILL). So `ext=1` is
  now redundant for RC sessions and an API caller need not know the launch method. Peer
  (home-ops) hit this repeatedly: `/stop?proj=X` returned "idle" for terminal-born RC
  sessions it hadn't launched. The `stop()` tmux-first check makes the fallback safe (a live
  tmux session takes the graceful path, never a pid-kill); `remote_stop` and the `/stop?ext=1`
  route branch are removed as redundant (a legacy `ext=1` is ignored, not an error). The
  fallback deliberately stops at external RC — a plain `/stop` never reaps a desk claude
  (the user's own desktop session); that stays the explicit desk ✕ / `desk=1`.

- 2026-09-13: The launcher now surfaces external Remote Control sessions — a
  `claude --remote-control` started in a terminal or by the app, not by a launcher tap.
  Matt had five such sessions live (home-ops, claims, remoteclaude, raidrush, home-projects)
  showing nothing in the launcher, because detection only knew launcher tmux `rc-` sessions
  (📱) and plain desk claude (🖥), and explicitly excluded `--remote-control` processes from
  the desk scan. They now get a third badge (📡, purple) matched to their project by cwd, with
  a ✕ that closes them. `rc_desk`'s process scan was generalized to classify RC vs non-RC;
  `status_payload` reports `extrc = rc_projects() - running` (a project with a launcher tmux
  session stays 📱, not external). `remote_stop` guards against pid-killing a launcher-managed
  session (routes to the tmux stop if the project actually has a session), and `stop()` now
  invalidates the RC scan cache so a just-closed session doesn't briefly reappear as external.
  Size cap raised 400->410 (rc_sessions); a view/lifecycle split of rc_sessions is the
  committed next refactor. NOTE: none of this is live until the launcher is reloaded.

- 2026-09-13: Remote Control session names are now hostname-prefixed (`frostwrym/proj`), so
  the Claude mobile app's own session list shows which sessions were started on the Mac —
  Matt wanted the app itself to say a session came from the computer. Display-only via a new
  `rc_name()`; the tmux session name and all launcher tracking are unchanged.

- 2026-09-13: A phone-editable settings panel on the launcher page with two toggles — Fork
  (branch the conversation on resume) and Worktree (isolate each session in its own git
  worktree) — both default off and remembered across restarts. Matt uses neither and wanted
  them switchable rather than env-only. New `rc_settings.py` holds the persisted store
  (`~/.config/rc-launcher/settings.json`, atomic write mirroring `add_root`) and resolves
  `resume()`/`spawn()` from it, falling back to the `RC_RESUME`/`RC_SPAWN` env defaults when
  unset; a torn/absent/non-UTF8/malformed file reads as defaults so it can't break a launch,
  and concurrent toggle taps are serialized so neither is lost. Fork only applies to a
  same-dir resume, so the UI reports it off and disables its checkbox while Worktree is on
  (a worktree session launches fresh and never resumes). New GET `/settings` route
  (token-gated). Extracted to its own module because it pushed `rc_config` over the
  size cap; the cap was raised 375->400 for the takeover + settings growth (see
  tests/test_size_cap.py).

- 2026-09-13: `/launch` now always takes over. A live `rc-<proj>` session is no longer a
  no-op "already" — launch reaps it (graceful stop) and any desktop claude rooted in the
  project, then starts one fresh remote session, so relaunching from the phone lands a single
  clean client instead of doing nothing or racing a second client onto the same thread. Matt
  hit this: a launcher/API-started session plus a hand-started `claude --continue` in the same
  dir left two clients colliding, and a phone relaunch just returned "already". The `RC_TAKEOVER`
  opt-out is removed (Matt never used the "leave it running" behavior and wanted no switch);
  takeover is unconditional. A prior session that survives SIGINT and kill-session now fails
  loudly ("prior session would not stop for takeover") rather than silently attaching to and
  reporting "launched" over the old one. Limit unchanged: a pure phone/relay session with no
  local process can't be evicted — the `claude` CLI has no non-interactive takeover flag.

- 2026-09-13: `stop()` returns "idle" (not "stopped") when no `rc-<proj>` session exists, so a
  wrong or unmanaged proj no longer reads as a successful kill — flagged by the home-ops
  session after `/stop` on a non-launcher session returned `{"status":"stopped"}` though
  nothing was killed. Mirrors `desk_stop`'s idle/stopped vocabulary; the page already renders
  "idle" as "was already closed". "stopped" is now only a confirmed kill of a live session.

- 2026-09-12: README "File share" now states the share is read-write and that secrets must
  never be left in it — because a global CLAUDE.md audit (home-ops) found this repo's docs were
  the only place the writable fact was missing, and the global file had once been condensed to
  "read-only" for lack of a second source. Edited from the home-ops session.

- Paid down the 2026-09-06 audit (all nine findings).
  - **Docs caught up to the trio.** RUNBOOK Verify/Troubleshooting now cover `install.sh
    --reload` + `curl :8787/version` (the stale-serve fix was undocumented); the watchdog is
    described as login + disk + launcher-liveness (not login-only) in RUNBOOK and README, log
    sample updated to `login=ok build=<stamp>`; module maps gained rc_upload.js/rc_download.js
    and rc_claude/rc_state.
  - **Single-sourced the settings.json hook merge.** rc_state_hook gained install_hook/
    remove_hook (+ `--install-hook`/`--remove-hook` CLI); install.sh/uninstall.sh call them
    instead of embedding the JSON-merge Python twice. Hardened per the panel: remove iterates
    only the six EVENTS and skips non-list entries (an unrelated/corrupt event can't abort
    uninstall), empty/malformed settings.json is left unchanged with a message, and it is the
    exact inverse of install. First real test coverage of that merge.
  - **Small fixes.** rc_config PORT tolerates an empty `RC_LAUNCHER_PORT` (matches the
    healthcheck); MIN_FREE_GB straddled at 5.0 so the floor can't silently drift; a tracked
    `tests/test_size_cap.py` enforces the 375-line module cap (was honor-system, silently
    violated) and `.claude/review.toml` bumped to 375 (rc_sessions is honest work, not a
    split); `ty check rc_*.py` added to CI; _build_stamp docstring corrected; an
    ensure_trusted concurrency stress test. Two trailing-comment reflows cleaned.
## 2026-09-06

- Multiple project roots + an interface to add them. Beyond the primary `~/projects`, the
  launcher now serves additional root directories: each root's children list as
  `<basename>/<name>` (reusing the group/name identity — tmux `+` substitution, desk badge,
  membership guard all carry over), so projects can live in several locations with no reorg.
  Roots come from `RC_PROJECT_ROOTS` (env) plus a runtime-editable `~/.config/rc-launcher/
  roots.json` that a token-gated `GET /addroot` appends to, so a root added from the phone's
  "+ root" control shows on the next poll with no reload. Designed via an ultracode workflow
  (model + route/UI + security pre-mortem) and hardened through a defect pass + 3-model panel:
  JSON persistence (not line-based, so a path can't inject a second root), roots stored
  realpath'd with symlinked children filtered out (containment like the file share), the name
  segment re-validated in `project_dir` so a crafted `..`/absolute part can't escape, add-time
  rejection of `/`/`$HOME`/system-adjacent/PARENT-overlapping/nested roots, `create()` refuses
  a configured root label (even a currently-down one, so it can't shadow it), and the temp
  file is unlinked on a write failure. Backward-compat is structural: with no roots configured
  the primary tree behaves byte-identically. Known limit: `extra_roots()` is uncached on the
  poll thread, so a mount that dies after being added can wedge polls (the same exposure the
  primary root already has).
- Two-level project support (REORG-PLAN Phase 1), opt-in and transition-safe. Set
  `RC_PROJECT_GROUPS` (comma-separated, e.g. `work,hobby`) and any top-level dir with that
  name becomes a category: its children list as `group/name`, while every other dir stays a
  flat project. Empty/unset = flat, so it is a no-op until you declare buckets. `session_name`
  swaps the `/` for `+` (a slash breaks tmux `send-keys` targeting; `+` round-trips and NAME_RE
  forbids it in a segment); `running()` maps it back. Verified live: `claude remote-control
  --name work/aws` accepts the slash. Defect pass + 3-model panel hardened it: groups are
  opt-in (an empty install default had made a five-name code default inert), `create()` rejects
  a category name (it bypasses the membership guard, would spawn an unstoppable `rc-<group>`),
  the desk badge maps grouped projects to `group/name` (else the dot vanished), the inner
  category listdir is guarded, and `RC_PROJECT_GROUPS` trims whitespace. Traversal and the
  `+` round-trip confirmed safe (running() output never reaches a path op). Not done here:
  grouped UI section headers and nested project creation from the phone.
- Project names must now start with a letter or digit — leading-underscore meta/scratch dirs
  (`_archive`, `_baselines`) were listing as projects, the underscore equivalent of the dot-dir
  bug. `NAME_RE` is `^[A-Za-z0-9][A-Za-z0-9_-]*$`: interior `_`/`-` stay valid (`my_project`),
  a leading `_` or `-` (the latter a shell/tmux arg-injection shape) is rejected, in one gate
  shared by `projects()`, `create()`, `stop()` and the page JS. Confirmed live: 74 -> 72.
- Operational trio + a concurrency fix (from the 2026-09-06 improvement analysis).
  - **Healthcheck now watches more than login.** rc_healthcheck gained `check_disk` (statvfs
    on / and the share, alert < 5 GiB — the failure that silently downed the launcher) and
    `check_launcher` (GET the new unauthenticated /version; alert if the launcher is wedged
    or crash-looping, which the login probe can't see). It reads PORT/SHARE from env, still
    importing only rc_claude so it stays independent of the launcher tree.
  - **A verifiable reload.** `install.sh --reload` restarts only the launcher service (no
    reinstall), and a new unauthenticated `/version` returns a 12-hex hash of the shipped
    rc_*.py (`rc_config.VERSION`), so `curl localhost:8787/version` confirms edited code went
    live — a week of commits had served stale until a manual kickstart. Verified end to end:
    edit -> reload -> the stamp advances.
  - **Concurrency fix.** ensure_trusted wrote ~/.claude.json through a FIXED temp name, so two
    concurrent first-time-trust launches of different projects could tear claude's own global
    config and 500 the loser. Now a unique tempfile.mkstemp + os.replace; a write failure
    (disk full) logs and continues instead of 500-ing or orphaning the temp.
  - Gate (defect pass + 3-model panel): check_launcher also catches http.client.HTTPException
    (a truncated/malformed reply) and non-dict JSON; the liveness probe opens past HTTP_PROXY
    so a corporate proxy can't false-alarm; empty RC_LAUNCHER_PORT no longer ValueErrors at
    import; --reload reports a failed restart. All fixes mutation-pinned.

## 2026-09-05

- Worked the 2026-09-05 audit backlog (the actionable items; launcher screenshot excepted).
  Tests: browser download logic extracted to a testable `rc_download.js` (size-cap decision,
  progress text, `hum`) with `node --test` pinning the 256 MB boundary the page never
  asserted; `death_reason` gains a marker-TRAILING case and a `credential` case; `_upload`
  rejects offset>total (400 "bad total"); a symlinked `RC_PROJECTS_PARENT` is pinned to key
  on the physical path. Behavior: `rc_desk.takeover` times its SIGTERM grace with
  `monotonic` (an NTP/DST step can no longer shorten it); `TTLCache.invalidate` prunes the
  single-flight locks too. Cleanup: `cfg.project_dir(proj)` replaces `os.path.join(cfg.PARENT,
  proj)` at 7 sites; the four Kotlin `@Suppress("DEPRECATION")` now say why (systemUiVisibility,
  startActivityForResult, pre-33 getParcelableExtra).
- Gate on that batch (3-model panel): `TTLCache.invalidate` now bumps a generation instead
  of clearing `_inflight` wholesale — a fill in flight when invalidate fires is pre-invalidate
  and its cache write is dropped (the clear had let a stale result overwrite a fresh one,
  last-writer-wins), and each key's single-flight lock is pruned after its own fill; a
  threaded test pins both. `rc_templates` reads the JS assets with `encoding="utf-8"` so a
  C/POSIX-locale host can't crash at import on a non-ASCII byte (latent since rc_upload.js).
  The files page treats an unknown Content-Length as native download (no buffering an
  unbounded body).
- Project names no longer allow a dot. A `.` in a name is a tmux target metacharacter:
  `=rc-<name>` parses as `session.pane`, so a dotted session (e.g. an accidentally-created
  `.claude`) is untargetable — `stop()` operates on a nonexistent pane, and `graceful_stop`
  reads "no such session" as gone and reports "stopped" while the session lives on. Dropping
  `.` from `NAME_RE` (the one gate `projects()`, `create()` and `stop()` share) also stops
  dot-directories like `.claude`/`.ruff_cache` being listed as projects. No existing project
  dir had a dot.
- Downloads confirm like uploads do: tapping a file on the files page shows "⬇ name…" in a
  new status line, then "✓ downloaded name (size)" or "✗ name failed". In a browser the page
  fetches the bytes itself (streamed, with a percentage while it runs) and hands them to a
  download link — buffered in memory, so it suits the share's documents rather than
  multi-GB files. In the Android app the native DownloadManager still saves the file (to
  Downloads, with the system notification); the app now tags its UA (`rc-launcher-app/1`),
  keeps the download id → name map, and on the completion broadcast runs
  `rcDownloadDone(name, ok)` in the page — built by a pure `DownloadLogic.doneScript` that
  escapes the name as a JS literal (JVM-tested, incl. a `"</script>` name). Older pages
  without the hook are a no-op.
  Gate (3-model panel + defect pass): `registerReceiver` is branched on API 33 (the flag form
  is mandatory there and absent below); the receiver acts only on a terminal DownloadManager
  status so a spoofed broadcast (it is exported by necessity) cannot mark a running download
  failed; the id→name map is process-wide so an Activity recreation still resolves it; the
  JS-literal escaper covers every C0 control (a NUL in a name); files over 256 MB skip the
  in-memory fetch and go to the browser's native download. Known limit: in a browser the
  programmatic click of the download link happens after the fetch, outside the tap's
  activation window — Firefox/LibreWolf and Chrome honour it, Safari may not. Defect pass:
  the server serves files inline, so in a browser a tap on something it renders (PDF,
  image, text, video) still opens it as before and modifier-clicks stay native — only
  files a browser would save anyway (APK, archives, office docs) take the fetch path;
  downloads run one at a time so the status line is never shared; a disabled Download
  Manager (null `query()`) reads as gone instead of crashing the receiver; the escaper
  tests assert exact strings incl. U+2028/2029; the route test runs `node --check` on
  the page script (skips without node) instead of matching substrings only.

## 2026-09-04

- rc_tmux's module docstring still said the launcher's `stop()` used "the older fire-and-forget
  sequence" — true for the two hours between the cut and 64491ce, false since. Caught by
  `/grade`'s debt-marker count (it matched the word TODO in that sentence). Tier T, doc only.
- Gate on the quality pass: the defect subagent caught the one weakening in it — the
  `lambda *_` stub that vulture's unused-`addr` hint produced no longer pinned that
  `Server.handle_error` forwards exactly `(request, client_address)` to `super()`; the stub
  records the pair again and the test asserts it (mutant `super().handle_error(request)`
  killed). `restore_globals`'s docstring now says its restores run LAST (addCleanup is
  LIFO), the ordering hazard the pass exposed by dropping two fixtures' own `try/finally`.
- Readability pass over what the rc_sessions cut left behind (comments and test
  scaffolding only; no source expression changed, AST-verified per file). Four module
  docstrings still named rc_launcher for jobs that moved — rc_page pointed at
  `rc_launcher.page()`, rc_state and rc_claude listed rc_launcher as the importer, and
  _harness never mentioned MockedToolsCase. Eight `# --- ... ---` section headers in the
  test files described blocks that had travelled to a different file (test_desk's
  "death_reason", test_orchestration's "_run / _pid_cwd / _alive", test_upload's "auth")
  and are deleted; the nine accurate ones stay. 59 statements were exploded across three
  lines only because a trailing comment defeats `ruff format`'s line fit — the comment now
  sits above and the statement is one line, which is the reflow the 2026-09-02 audit asked
  for "when next touching them"; rc_config's env block reads as a settings table now.
  Three tests dropped hand-rolled save/restore of `os.path.islink`/`os.readlink`/`time.time`
  that `restore_globals()` has covered since the cut, and nine exploded
  `addCleanup(setattr, ...)` calls in test_hooks became `_harness.keep()`. 144 tests green
  before and after, 12 node, ruff format + check clean.

- Gate on the cut (defect pass, live oracle): the "graceful" stop never was — claude's TUI
  answers a single Ctrl-C with "Press Ctrl-C again to exit" and stays up (verified live on
  2.1.260: one C-c, or two 4s apart, leave it running; two 0.4s apart exit it), so every ✕
  since the first commit fell through to the SIGHUP kill the docstring said it avoided.
  `graceful_stop` sends the double Ctrl-C now. Also from that pass: `git status` in the
  poll took `index.lock` and would race a desk `git add` — `--no-optional-locks` on every
  launcher git call; `ttl_cached` is single-flight (concurrent misses on a key wait for one
  computation instead of each forking); install.sh's hook-command substitution could fail
  silently under `set -e` (prefix assignments escape errexit) and register six empty
  commands — assigned and checked on its own line; `RC_GIT_TTL`'s new 30s default and the
  `/stop` "failed" payload are pinned at the route; two test classes gained the isolation
  the rest have. Panel: 2 of 3 models, both leads refuted by inspection and recorded.
- `stop()` confirms: it now runs `rc_tmux.graceful_stop()` (SIGINT, wait up to
  `RC_STOP_WAIT`, kill-session only as fallback, then check) and answers "failed" with a
  reason when the session is still alive — the ✕ used to say "stopped" after a 2s sleep
  without looking, and the page now toasts the failure instead of clearing the dot.
- Branch/dirty badges follow the poll: `status_payload()` carries `git` (and the project
  list, so `page()` scans once), the page updates `GITSTATES` on every `/status`; the
  per-project TTL cache bounds it to one `git status` per repo per window, and
  `RC_GIT_TTL` defaults to 30s (was 15) since the poll now drives it.
- The state-hook command string has one source: `rc_state_hook.py --hook-command <repo>`;
  install.sh registers and uninstall.sh removes whatever it prints, and a test asserts the
  literal never reappears in either script (they used to each embed a copy).
- **The `rc_sessions.py` cut, and the leaves it needed** (the 2026-09-02 Next entry, in the
  order that entry specified). rc_launcher.py was 1117 lines doing eight jobs; it is now
  340 and does one — auth, routing, request framing and the /files byte-pushing. Around it:
  `rc_config.py` (every env-derived setting, `log_event`, `projects()`, one `ttl_cached`
  decorator), `rc_tmux.py` (the binary, `tmux()`, `session_name`, `has_session`,
  `graceful_stop`), `rc_git.py` (branch/dirty + the opt-in snapshot), `rc_desk.py` (the
  desk-claude scan and takeover), `rc_sessions.py` (starting, describing and closing the
  sessions a tap drives) and `rc_share.py` (the ~/rc-share boundary, its listing, the
  `.rcpart` sweep). rc_templates.py keeps only what both pages share plus `fill()`/`js()`;
  `rc_page.py` and `rc_files_page.py` hold one template each (verified byte-identical to
  the pre-split constants). The import graph is acyclic and layered — rc_config is what
  makes that possible: `launch()` reads `SHARE` and both clusters need
  `log_event`/`projects()`/`NAME_RE` plus the env globals, so extracting a cluster while
  importing those from the launcher would have been the repo's only cycle. No behavior
  change: 138 tests green before and after, and a live launcher was driven end to end
  (page renders with no unfilled placeholder, /status, /files, a finalized upload, a 403
  logged path-only).
  - Folded in along the way, all from the same entry: `PARENT` is realpath'd the way
    `SHARE` already was (the desk scan and takeover compare physical cwds read back from
    lsof and /proc, so a symlinked or trailing-slashed `~/projects` silently matched
    nothing); the three TTL caches the launcher had grown in three shapes (an lru_cache
    over a time bucket, a dict+lock keyed per project, a tuple+lock+hand-rolled
    invalidate) are one `ttl_cached` decorator with a uniform `.invalidate()`; one
    `status_payload()` now feeds both `page()` and `/status`, which were assembling the
    same four keys twice. `rc_guard.py` drops its second `RC_TMUX_BIN` default, its own
    `has-session` call, its own `rc-{proj}` and its own graceful stop, and calls
    `rc_tmux` — the second real consumer that justified that leaf.
  - **Deviation to note:** the login probe was an `lru_cache` over a 60s wall-clock bucket
    and is now a rolling 60s TTL (`cfg.LOGIN_TTL`, still hardcoded — it is the one TTL
    without an env knob). Same cost profile and the same reason
    for existing, but the expiry is per-entry-age rather than aligned to the minute, so a
    probe taken at :59 now lives to the next :59 instead of expiring at :00.
  - Not changed, deliberately: the launcher's `stop()` still sleeps 2s and reports
    "stopped" without confirming, rather than adopting `rc_tmux.graceful_stop()`. That is
    a product change (the desk-✕ toast item), not a refactor, so it stays in TODO.md.
- Tests follow the source seams: `tests/test_git.py` (the branch/dirty parse, both
  degradations, the cache on both sides, snapshot), `tests/test_desk.py` (the probe scan,
  the cwd boundary, takeover escalation, the TTL), `tests/test_routes.py` (the launcher's
  own routes plus the share page) and `tests/test_files_auth.py` (the gate and its
  keep-alive framing) split out of test_functions/test_orchestration/test_upload; every
  test name is preserved and no assertion was weakened. Two fixtures moved into
  `tests/_harness.py` — `ServerCase` (the loopback server, a tmp SHARE and a known token)
  and `MockedToolsCase` (the whole mocked tmux/git/pgrep world) — which is what let those
  files split without copying a 45-line setUp four times. `restore_globals()` now also
  empties the three TTL caches on both sides of each test, replacing three different
  hand-rolled cache pokes (`_git_cache.clear()`, `_desk_cache = (0.0, [])`,
  `_login_status.cache_clear()`); the desk-stop test asserts the badge rescans on the next
  poll rather than reading a private cache tuple. No tracked .py is over 350 lines now
  (was 1117 and 538).
- Coverage: the measured set in pyproject and ci.yml is all sixteen shipped modules, and
  every one clears the per-file floor (98% aggregate, lowest file 93%). The comment shapes
  `ruff format` had left as three-line `if (\n cond\n ):` blocks in the handler were
  unwrapped with the comment moved above the line, as the 09-04 formatting note asked.


- Audit Now batch (2026-09-02's paydown, all seven entries): the resumed-upload truncate
  is pinned (a re-PUT below `have` must leave `have=450`, not report the stale tail as
  stored) along with `connection: close` on the write-error 200 and the 403 PUT, and a
  handler-level PUT to an escaping path; the four mutation-deletable launcher paths are
  pinned (a fresh launch with a live desk claude kills nothing; `RC_TAKEOVER=0` kills
  nothing on resume; the SIGTERM grace loop must run before SIGKILL; `ensure_trusted`
  lands the trust flag; `RC_PROJECT` is in the session env) — all eight mutants re-run on
  the real tree and killed, source md5-restored and bytecode purged after each; the
  `RC_LAUNCHER_TOKEN` env fallback is deleted (panel-rated High: an env-carried token is
  readable via ps/launchctl and inherited by every child — the channel the 08-16
  remediation closed); two hollow guard tests and the JS 'gives up' test now discriminate
  (the JS one carries the onRetry tripwire so a stall-counting regression fails instead
  of hanging node); `serve_forever(poll_interval=0.05)` — the suite fell from ~20s to
  under 5s. Small fixes promoted by the panel: `create()` catches `FileExistsError` (a
  double-tap raced `os.makedirs` and 500'd), the hook fails loud on an unknown event
  instead of painting "working", `rows_html` renders an OSError as "unreadable" not
  "empty" (its pin flipped in the same commit), `stopSess` toasts "was already closed" on
  an idle desk-✕ instead of lying, the dead `json=1` on the /create fetch is gone, and
  `/launch?desk=1` is pinned to launch (the audit's half-pin).
- Docs: RUNBOOK's Linux-takeover claim was inverted (it said "degrades to a no-op" while
  the code has read `/proc/<pid>/cwd` since the first commit) — now "untested there";
  `RC_SPAWN`/`RC_SNAPSHOT` are written into the service env by install.sh, so the
  "flip it in the plist" instruction survives a re-install; version pin to 2.1.258 with
  a re-verify note (the `remote-control` subcommand behind `RC_SPAWN=worktree|session` no
  longer appears in `claude --help` — those modes are unverified on current builds);
  retired "read-only" wording in install.sh and the `_files` docstring; rc_guard.sh's
  RUNBOOK cross-reference; the Android build's default host is `rc-launcher.local`, not a
  `192.168.1.x` address in a public repo; CHANGELOG backfilled for f364ea8 and 8e989a7.
  Not done: docs/launcher.png needs a phone screenshot of the current page.

- `ruff format` adopted repo-wide and gated: 13 of 22 .py files reformatted (whitespace,
  quotes, wrapping only — every tracked module parses to an identical AST before and after,
  17 of 17), `ruff format --check .` added to ci.yml. Closes the audit's open decision; the
  drift had reached 6 of 8 shipped modules with nothing enforcing either way. Cosmetic cost:
  ruff splits a few long lines with trailing comments into three-line shapes — move those
  comments above the line when next touching them.
- Test flake fixed: the 411-without-Content-Length pin read the response with one `recv`
  and the JSON body can trail the headers in a second segment; reads to EOF now (the server
  sends `Connection: close`). Passed 5/5 after; it had passed on the day it was written.

## 2026-09-02

- Surface polish on top of the readability pass (mechanical, no behavior change):
  `Handler.log_message` drops its two unused params (`format` also shadowed the builtin) for
  `*_`, so the silenced-access-log override no longer advertises a signature it ignores;
  `_PROMPT_ANSWERS` and rc_status's `GLYPH` become `MappingProxyType` with tuple keystrokes,
  matching `rc_state.RANK` — these are read-only tables and nothing should be able to write
  them at runtime. rc_guard's two vocabulary frozensets, its `parents` set, the `rc_status`
  subprocess call and the still-alive warning go back to the repo's hand-wrapped style from
  the one-item-per-line form a formatter had left. 127 green, ruff clean.

- Gate on the readability pass: the defect subagent found `_git()` had silently added
  `text=True` to snapshot()'s two returncode-only git calls, so an undecodable byte in git's
  stderr would raise `UnicodeDecodeError` out of an unguarded `launch()` — the one place
  the refactor widened an exception surface; those calls take `text=False` now, pinned by
  a kwargs-capturing test. The changed-line ratchet also flagged four pre-existing error
  paths the refactor moved (411 without Content-Length, `launch_reason`, the failed
  `/launch?json=1` reason, the HTML fallback); each got the test it asked for instead of a
  lower number. Panel: 2 of 3 models (xAI returned 403, credits exhausted).
- Readability pass (`/optimize`, quality-only, no behavior change): one `_json_error` for the
  eight JSON refusals (compact separators keep the wire bytes identical to the literals),
  one `_is_files` for the four `/files` predicates, `do_GET`'s six-branch ladder as a `match`,
  and a `_git()` helper beside `_tmux()` for the four `git -C` calls — why: the launcher's HTTP
  surface had eight near-identical error sends and four copies of a confinement predicate, each
  a place the next edit could drift. `_git_state` reads branch/dirty with `next`/`any` instead of
  a two-variable loop; `sweep_rcparts` walks one flattened generator. rc_guard's `live_sess` now
  calls `session_alive` instead of re-inlining `tmux has-session` (two definitions of "is it
  alive" could drift apart), stops shadowing its `parent` parameter, and prints the menu as one
  block. rc_claude's `auth_status` narrows its `try` to the two calls that can fail. Tests: one
  `respond()`/`desk()` in `_harness` replaces six inline pgrep/ps/lsof responders, plus
  `share_dir`/`spawn_ok`/`env` for the setUp boilerplate (127 green before and after, -45 lines).

- Whole-repo audit (`/audit`, four read-only finders + cross-family panel): net A- —
  architecture A-, code A, tests B+, process A-. Tests dropped from A- because 54 targeted
  mutants on shadow copies left 36 green, four of them on load-bearing launcher paths (the
  takeover guard, its SIGTERM grace loop, the `ensure_trusted` call site, `RC_PROJECT` in the
  session env) and one on the resumed-upload truncate that a reproduction showed reporting a
  stale tail as stored. Process found one inverted RUNBOOK claim (Linux takeover "no-op" while
  the code reads /proc) and one half-true invariant (RC_SPAWN "in the plist" that the installer
  overwrites). TODO.md carries the dated paydown (Now 2026-09-05, Next 2026-09-12) and two
  operator decisions (gate `ruff format`; where the refutation record lives in a repo that
  gitignores `.claude/`). Scorecard the same morning: A+ (97.2% over 8 files, 0 lint, 0 debt
  markers) — the countable half cannot see any of the above, which is the point of running both.

## 2026-08-26

- Desk-side launch guard (`rc_guard.py` + `rc_guard.sh`, opt-in like the prompt tag):
  a desk `claude` wrapped with `_rc_guard` no longer launches blind while a phone
  (remote-control) session owns the project — it offers attach (one conversation, desk
  and phone), takeover (close the remote session the way the launcher's stop() does,
  resume the thread at the desk), a separate fresh session, or quit. Hit live: desk
  `claude --continue` under a running rc-* session died with "No conversation found to
  continue"; the launcher guarded the phone->desk direction, nothing guarded desk->phone.
  Started as zsh-only, rebuilt same-day as stdlib Python behind one bash+zsh shim so the
  logic is unit-tested (19 tests incl. a real-pty keypress; in the coverage floor at 99%)
  and one implementation serves every host the launcher runs on. The Tier-H gate's
  panel + defect pass then landed six fixes before it shipped: a missing tmux failed
  CLOSED (traceback -> exit 1 -> shim read "quit" -> every desk launch blocked; now "no
  tmux" means "no rc session"); a trailing slash on `RC_PROJECTS_PARENT` or a symlinked
  parent silently disabled detection (both paths realpath'd now); `[a]` inside an
  existing tmux client used `attach`, which tmux refuses (`switch-client` under `$TMUX`);
  takeover fired kill-session on a fixed 2s timer and returned PROCEED regardless (now
  polls has-session up to 5s, kills only as fallback, refuses to launch if the session
  survives); `claude --version`/`--help`/`mcp …`/`--resume=id` popped the menu; and the
  pty test raced a 50ms timer against `setraw`'s TCSAFLUSH (polls for raw mode now — the
  timer version hung a loaded runner forever). A second panel pass on the fixed code
  added two more: a project dir that is itself a symlink never matched (getcwd() is
  physical; the shell's logical `$PWD` is now tried first when it is the same dir, and
  the parent in both forms — macOS's /var -> /private/var made the test fail before
  the fix did), and `RC_PROJECTS_PARENT=/` produced `//` and matched nothing. Six
  further panel/defect leads were dismissed with an oracle each (recorded in
  `.claude/refutations.md`, local — that dir is gitignored here). No Windows port by
  design: the guard checks local tmux sessions on the launcher host, and the launcher
  (tmux + launchd/systemd) cannot run on Windows — a Windows desk reaches the host over
  SSH, where the shim already applies.
- Every launcher tmux `-t` target is now the exact-match `=name` form: bare `-t`
  prefix-matches, so with `rc-alpha` absent and `rc-alpha-sub` live, alpha's stop()
  C-c'd the sibling and launch() reported "already" (verified against a live tmux;
  found while building the guard — the sibling-prefix class from the kill-scope audit
  pin, one layer down). Pinned by a mutant-verified test.

## 2026-08-17

- *(backfilled 2026-09-04)* `[tool.coverage.run] source` declared in pyproject (f364ea8): a
  bare `coverage run` measures the shipped modules, same as CI's explicit `--source`.
- *(backfilled 2026-09-04)* `uv.lock` gitignored (8e989a7): uv runs the review scripts here
  now and the lock is tool residue, not project state.
- Readability pass, no behavior change: one `_tmux()` wrapper now carries the twelve
  captured tmux control calls, so `capture_output=True` stopped outweighing the commands
  in `_spawn`/`stop`/`launch` (`new-session` stays raw — it is the one call whose stderr
  is meant to reach the launcher log); `path[len("/files"):]` became `removeprefix` at
  four sites, with `_files` binding it once instead of recomputing it; `running()` dropped
  its magic `line[3:]`; and `EVENT_STATE` moved up beside `RANK` in rc_state so the two
  vocabulary tables can be diffed by eye. Polish pass on top: `_upload`'s folder guard
  binds `os.path.dirname` once (walrus), and `RANK`/`EVENT_STATE` are `MappingProxyType`
  now — the shared state vocabulary can no longer be mutated across module boundaries,
  which is the drift rc_state exists to prevent, as a runtime property instead of a
  convention. 105/105 tests unchanged throughout.
- Evening-audit Now trio: pinned the kill-scope cwd boundary (a bare-startswith mutant
  survived while ~/projects holds live sibling-prefix pairs the mutant would cross-kill;
  panel-confirmed High) and the lookalike-binary comm check; pinned the ≥400 log's token
  redaction (reverting it kept the suite green — the last unpinned leg of the token
  remediation); rewrote RUNBOOK's two stale "read-only by design" share claims in the
  name-the-hazard form — the second stale invariant caught in that doc in two days, both
  by the half-true survival mechanism.
- Audit Next batch: one `_desk_claude_pids()` generator is now the single definition of
  "desk claude" for both the badge scan and the kill/takeover paths (two verbatim copies
  could drift scopes apart silently); `_settle_prompt` hoists the interactive-prompt
  policy out of `_spawn` as a data table; and seven knob-level test pins landed (git
  timeout requested, PATH tail exact, JS mid-transfer stall cap — the last unguarded
  spin — hook event trio, `_fill` ordering, TTL expiry on both caches, the real-pgrep
  unit-test leak stubbed + `_desk_cache` restored per test).
- Audit paydown (the 2026-08-17 audit's Now batch): pinned `has_desk_thread`'s two
  load-bearing properties (sdk-cli discrimination + the 256KiB read cap — both were
  mutation-deletable with a green suite) and the `/stop?desk=1` route wiring (the desk ✕
  could phantom-"stop" nothing); added `rc_templates` to the coverage floors; synced the
  three token-era doc claims (RUNBOOK's *don't-undo* list literally instructed re-creating
  the removed leak channel), the stale subcommand launch phrasing, and the ✕/desk-badge
  behavior into README/RUNBOOK; backfilled the two missing 2026-08-16 entries below.

## 2026-08-16

- *(backfilled)* Session-location icons on the launcher: 📱 for launcher-run sessions,
  🖥 for desk sessions — reads faster at a glance than the word tags they replaced.
- *(backfilled)* Graceful desk-session close: the ✕ on a desk-badged row SIGTERMs the
  desk claude via `/stop?desk=1` (transcript flushed, relay archived, thread resumable),
  with the scan cache invalidated so the badge clears on the next poll.

- The idle "Claude is waiting for your input" notification no longer paints a session
  amber "waiting" — under bypassPermissions it is nearly the only Notification that
  fires, so every finished session (often just showing a suggested next prompt) looked
  blocked. Idle ping -> idle; permission/question notifications still read waiting.

- Headless launches no longer hang invisibly at interactive prompts: a huge thread now
  makes claude ask "resume from summary or full?" before it registers with the relay, so
  a phone tap read "launched" while the session sat at a prompt nobody could see (hit
  live on a 9h/833k-token bigproj thread — three taps, zero appearances in the app).
  _spawn now auto-answers the resume-cost prompt with "Resume full session as-is"
  (owner's standing preference: never compact, always full resume) and fails loudly
  with the prompt text for any other confirm-style screen.

- Launcher shows live desk sessions: a blue "desk" dot/tag on projects where a plain
  interactive `claude` is running (auto-paired with the phone app but invisible to the
  launcher's tmux-based dots — the owner hit this twice in one afternoon). Detection is a
  TTL-cached pgrep/cwd scan; bridge-pointer.json was rejected after live testing (desk
  sessions don't reliably write one; stale ones point at dead pids).
- Backlog paydown across four areas (each independently reviewed before merge):
  - Browser upload client rewritten around a tested pure policy (`rc_upload.js`, spliced
    into the files page; 11 node-test cases mirroring the Android `UploadLogicTest`).
    Fixes four client bugs: a failed HEAD probe was treated as offset 0 (restarting the
    PUT truncates the server's kept partial — the exact policy the Kotlin client pins
    against), zero-byte files faked success, a failed upload's message was wiped by the
    unconditional page reload, and the sort tie-break inherited the primary direction.
    CI now runs the JS suite.
  - Launcher: breadcrumb links no longer double-percent-encode (dirs with spaces/# were
    404ing from the crumb), phone sessions get `~/.local/bin` on PATH via a per-session
    tmux `-e` (MCP servers/hooks spawned by name failed remotely; the plist route was
    non-deterministic — tmux sessions inherit the server's env), `has_desk_thread` reads
    only the first 256KB per transcript (one project's transcript is 525MB), `_fill`
    orders keys longest-first, `rows_html` drops a redundant stat syscall, and the
    sort-key test gained a mixed-case fixture.
  - Android share target: zero-byte files now report "empty file — skipped" instead of
    silently faking success (the server rejects total<=0 by design).
  - RUNBOOK: documented the X-Rc-* resumable-upload wire contract (implemented in three
    runtimes with no spec until now), corrected the resume-symmetry claims to the
    post-fix reality, and dropped stray personal traces.
- Skip the resume attempt when nothing is locally resumable: `launch()` now checks for a
  desk (`entrypoint: cli`/`claude-vscode`) transcript up front and goes straight to the
  fresh flag-form launch. The doomed `--continue` on phone-born projects could die *after*
  `_spawn`'s 3s aliveness window — logged as "launched", then the session evaporated with
  `remain-on-exit` already off (observed live on sandbox: "launched" at 13:46, no tmux session,
  app showing disconnected). Also removes the permanent 3s stall those projects paid per tap.
- Fresh same-dir launches use `claude --remote-control <name>` (the top-level flag) instead
  of the `remote-control` subcommand — the subcommand births relay-only threads that neither
  the desk nor the launcher's own resume can ever reopen, so every phone-created project
  silently lost desk continuity (and re-forked a fresh thread on each tap). Proven by A/B:
  sandbox (subcommand-born, 68/68 `sdk-cli` records, unresumable) vs a probe project
  (flag-born, phone conversation recalled at the desk via `claude --continue`).
  Affected projects self-heal on their next tap: the fallback now launches flag-form, so new
  turns land in a desk-resumable transcript (old relay-only history stays app-only). The
  resume fallback also logs the real death reason instead of a hardcoded "no history".
- Remove the auth token from every public and shared channel — a review panel found the
  `RC_TOKEN` GitHub secret was baked into CI debug APKs uploaded as artifacts on this
  public repo (downloadable by any logged-in GitHub user; 23 unexpired copies deleted,
  secret deleted, token rotated):
  - CI builds untokened APKs; the app asks once and keeps the credential in prefs
    (stable signing preserves it across updates). `UploadActivity` now reads the pasted
    credential too instead of the baked field it used to hard-require.
  - A value-independent CI guard fails the Android build if a token field, secret
    wiring, or an `RC_TOKEN` dex symbol ever reappears; artifacts expire after 7 days.
  - The token also left the LaunchAgent plist and systemd unit — the launcher reads the
    0600 token file directly, so service files are secret-free and rotation is
    write-file + kickstart.
  - Closed two local leak channels: the launcher's ≥400 access log now records the path
    only (the app's uploads carry `?token=` in the query), and `install.sh` no longer
    echoes the tokened URL into terminal scrollback.
  - `allowBackup="false"` so the tokened prefs URL stops leaving the device via Google
    Auto Backup; the paste dialog accepts a full URL for a non-default host.
  - `RC_HOST` for CI builds comes from a repo variable, keeping the tracked source on
    the generic placeholder.
- gitignore `coverage.json` (written by the coverage gate) — audit hygiene item.
- Start this changelog (standing per-project rule; first entry is the remediation above).
