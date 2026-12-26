# Refutations

Claims that cost a measurement to kill. Read this before proposing a finding; add to it
after refuting one. A refutation leaves no trace in the diff, so this file is the only
place it exists.

Written by `refute.py`; the format is parsed, so keep the `- key: value` shape.

## rc_launcher.py:136/479 carry uncommitted regressions (except narrowed to OSError; .lower() dropped from the sort key)

- scope: `rc_launcher.py`
- verdict: REFUTED
- measured: 2026-08-08
- commit: 7a530c1e1a75aa7a388d4737d965c226018a6368
- oracle: git diff --stat empty at HEAD; sed -n '136p;479p' shows both lines at committed values
- cost: one git diff + one sed
- unmeasured: none
- evidence: rc_launcher.py
- evidence_sha: 6e6dfa60242df66e

## The zsh fallback ${(%):-%x} in the bash/zsh source-dir resolver is brittle and can break guard initialization in supported zsh setups

- scope: `rc_guard.sh`
- verdict: REFUTED
- measured: 2026-08-26
- commit: f364ea82d40e8848ef2b7716249bb508b02aca64
- oracle: sourced rc_guard.sh live from both bash and zsh (non-interactive -c and inside a function); _RC_GUARD_DIR resolved to the repo dir in both; the (%) flag forces prompt expansion independent of shell options and bash never evaluates the fallback because BASH_SOURCE is set
- cost: two shell invocations
- unmeasured: zsh invoked with emulate sh / KSH_ARRAYS-style compat modes was not tried

## After the module cut the upload finalize writes its 200/JSON inside a contextlib.suppress(OSError) block so a successful PUT gets no terminal response; and launch() retries a failed resume without killing the dead tmux session first

- scope: `rc_sessions.py`
- verdict: REFUTED
- measured: 2026-09-04
- commit: 64491cee9aed9f8969308a0093994c603f663707
- oracle: grep: the only suppress(OSError) in rc_share.py is sweep_rcparts (unlink loop), _upload's _json is unguarded; rc_sessions._spawn kills the session on both the dead-pane and stuck-prompt paths exactly as origin/main's rc_launcher._spawn did (diffed); 141 tests incl. test_launch_fresh_after_failed_resume green
- cost: two greps and one git show
- unmeasured: a live tmux run of the resume-then-fresh fallback was not repeated on this build

## Dropping the fixtures' own try/finally in test_desk leaks the patched os.path.islink, os.readlink and time.time into later tests because restore_globals() does not cover nested stdlib attributes

- scope: `tests/_harness.py`
- verdict: REFUTED
- measured: 2026-09-04
- commit: e75844ef38d3b6a99a265d66beae2edc86905428
- oracle: tests/_harness.py _STDLIB lists (time,'time'), (os.path,'islink'), (os,'readlink'); ran tests.test_desk in a fresh interpreter and compared identities before/after: all three restored (True, True, True), islink('/proc/777/cwd') False after the suite; a keep()-as-no-op mutant is killed by two suite failures, so the restores are observed, not decorative
- cost: one subprocess run
- unmeasured: a cleanup registered after restore_globals() in setUp still runs while patches are live (LIFO); documented in the restore_globals docstring, not guarded

## check_launcher's except (OSError,...) misses urllib HTTPError on a non-2xx /version, and install.sh --reload runs before PORT is initialized so ${PORT} expands empty

- scope: `install.sh`
- verdict: REFUTED
- measured: 2026-09-06
- commit: 43fbada91e382ca99f32b76aa422f7b049c1acf3
- oracle: urllib.error.HTTPError subclasses URLError subclasses OSError, so a non-2xx is caught (verified in the class hierarchy); install.sh defines PORT at line 10 and the --reload block is inserted after line 20, so PORT is always set first (read the file)
- cost: reading the exception hierarchy and the install.sh line order
- unmeasured: none

## Changing PORT to os.environ.get('RC_LAUNCHER_PORT') or '8787' breaks an explicitly configured port 0 by coercing it to the default

- scope: `rc_config.py`
- verdict: REFUTED
- measured: 2026-09-06
- commit: f4b97a87cbdc1b7b70c1a805f36283ac6e1f2e17
- oracle: os.environ.get returns a string; the string '0' is truthy, so "0" or "8787" -> "0" -> int("0") -> 0. Only None (unset) or "" (empty) fall through to the default. Verified: RC_LAUNCHER_PORT=0 python3 -c 'import rc_config;print(rc_config.PORT)' prints 0
- cost: one interpreter line
- unmeasured: none

## The '/'->'+' session-name substitution and running()'s '+'->'/' inverse let a crafted tmux session (e.g. rc-x+..+.ssh) become an escaping proj like x/../.ssh, and project_dir(os.path.join(PARENT,proj)) has no containment check, so a '..' proj escapes PARENT

- scope: `rc_config.py`
- verdict: REFUTED
- measured: 2026-09-06
- commit: 92baeedcc9a14081cf27bd0ff91332bd2bd1ef6f
- oracle: grep: running() feeds only status_payload['running'] (rc_sessions.py:63) -> the page RUNNING set for display; it is never passed to project_dir or any path op. Every project_dir caller passes a NAME_RE-validated single segment (create, which also has no '/'), a membership-guarded proj (launch/stop/git/desk via 'proj not in projects()'), or a real os.listdir entry (projects). NAME_RE forbids '+' and '/' in a segment, so no launcher-created session name is ambiguous. A crafted external rc-* session yields only a spurious display badge, never a filesystem op.
- cost: two greps (running() consumers, project_dir callers)
- unmeasured: none

## In the multiroot feature: project_dir joins an added root + name with no realpath prefix check so a symlinked child escapes for launch/git; add_root's json.dump without fsync before os.replace risks a torn roots.json; extra_roots rejecting a basename that matches an unrelated PARENT dir is wrong; desk-scan truncating at the first segment after a root collapses distinct nested projects

- scope: `rc_desk.py`
- verdict: REFUTED
- measured: 2026-09-06
- commit: 84d741b22fa237ddad29723b1d2cfeec366a5ca0
- oracle: project_dir is only reached with a membership-guarded proj (launch/stop guard on 'proj in projects()') or a NAME_RE single segment (create); projects() already filters symlinked children via os.path.realpath(child).startswith(root+os.sep), so a symlink child is never in projects() and never reaches project_dir. os.replace is atomic (no torn file); fsync is durability-only and ensure_trusted sets the no-fsync precedent for this class of config write. The PARENT-basename block is the intended primary-namespace-wins collision rule (avoids an ambiguous label/name). Desk-scan's one-level truncation is correct: a project is one level under a root, so root/proj/sub maps to the proj, exactly as PARENT flat behavior does.
- cost: reading the membership guards, projects() symlink filter, and os.replace semantics
- unmeasured: a root on a mount that dies AFTER add is uncached on the /status poll thread (same exposure the primary PARENT os.listdir already has); a desk cwd reported non-realpath'd on macOS could miss its root prefix (display-only)

## The plain /stop external-RC fallback reaps a desk claude without desk=1, and/or stop() no longer returns 'idle' for a project with no tmux and no external RC

- scope: `rc_desk.py`
- verdict: REFUTED
- measured: 2026-09-14
- commit: cbde305f8d5b9dad3c2a9e07ce590f44a986e02d
- oracle: _sessions(proj, rc=True) filters is_rc, so close_remote only ever targets --remote-control processes and never a plain desk claude; _pid_stop returns ('idle') when close() yields no pids. Pinned by test_plain_stop_never_reaps_a_desk_claude (desk-only proj -> idle, killed==[]) and test_stop_falls_through_to_external_rc_when_no_tmux ('nomatch' -> idle)
- cost: one cross-family panel run (job 0453f55c); 2 of 3 models raised it from the scoped diff without seeing _sessions/close_remote/_pid_stop
- unmeasured: none

## Idempotent /launch can return 'already' forever on a stale/over-broad desk cache, or refuses to recover a stale/dead tmux wrapper (never reaped), stranding the project

- scope: `rc_sessions.py`
- verdict: REFUTED
- measured: 2026-09-19
- commit: 541cabc3f6b614295f2ef1e3a28ac039c164f982
- oracle: live_kind force-freshes rc_projects+desk_projects (invalidate) before the check, pinned by test_launch_freshness_a_stale_cache_does_not_refuse; a normally-exited session leaves no has_session=true zombie (remain-on-exit is off in steady state); recovery of any stuck session is /stop (closes any kind) then /launch, by design
- cost: one cross-family panel run (job cf4318b3); openai raised both from the scoped diff
- unmeasured: a tmux session wedged with remain-on-exit stuck ON was not exercised; recovery there is still /stop then /launch

## The family aliases (sonnet, opus, haiku, fable) passed bare to the claude CLI are only self-reported to resolve to the newest model, not verified

- scope: `rc_settings.py`
- verdict: REFUTED
- measured: 2026-11-15
- commit: eccb4884f5185d6e9a0030cc3c53e70639b69262
- oracle: claude -p --model <family> --output-format json, modelUsage keys on 2026-11-15: sonnet=claude-sonnet-5-5, opus=claude-opus-5-5, haiku=claude-haiku-5-5, fable=claude-fable-5-2 (CLI 2.1.325 (Claude Code))
- cost: four one-line CLI calls
- unmeasured: the mapping is the CLI binary's and moves with each CLI update; context window per resolved model not checked

## lsof escapes non-ASCII cwd bytes under launchd's C locale, so desk and external-RC detection fails for any root with a non-ASCII path

- scope: `rc_desk.py`
- verdict: REFUTED
- measured: 2026-12-16
- commit: bf01d43
- oracle: lsof run from Python under the LaunchAgent's environment returned a non-ASCII cwd intact, because Python's locale coercion gives the child LC_CTYPE=C.UTF-8
- cost: one scratch script
- unmeasured: a backslash or control character in a root path IS escaped and never matches (measured); left unfixed as not reachable here

## The scan skips children of the launcher process (ppid == own pid), so it can hide a real Claude session the launcher started and allow a second one

- scope: `rc_desk.py`
- verdict: REFUTED
- measured: 2026-12-22
- commit: f7aaaa4b9dfc3467e34bcb78aab4efe46a8ac2df
- oracle: ps parentage of every live session: parents are tmux or zsh, never the launcher; the only claude process the launcher starts directly is the auth status login check
- cost: one read-only ps check; raised by one panel model (lead 3e189a4b, job 50bb38e4)
- unmeasured: a future launch path that starts claude directly instead of through tmux would be hidden

## Removing a root fails with 409 while its parent is away, when RC_ROOT_PARENTS names the parent through a link

- scope: `go/v1_roots.go`, `go/projects.go`
- verdict: REFUTED
- measured: 2026-12-26
- commit: 92510c4f0c7a3362f11b1d66b76c885462e3bb34
- oracle: TestARootIsRemovedWhileItsLinkedParentIsAway and the last case of TestARootNamedInTheSettingIsNotRemoved: realpathFull resolves links as far as the path exists, so the parent still matches
- cost: one test run
- unmeasured: A parent whose link is itself on the missing disk

## ps lstart is too coarse or unsteady to tell two processes with one pid apart

- scope: `go/desk.go`
- verdict: REFUTED
- measured: 2026-12-26
- commit: 92510c4f0c7a3362f11b1d66b76c885462e3bb34
- oracle: 20 seconds of repeated ps on procps 3.3.17 and 4.0.4 gave one value each in about 20000 reads; a pid can only repeat within one second if the whole pid range is used up in it
- cost: 
- unmeasured: Clock changes of a second or more between the scan and the signal, which spare the process
