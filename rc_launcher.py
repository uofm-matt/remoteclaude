#!/usr/bin/env python3
"""Remote Control launcher — the HTTP surface.

Tap a project on your phone -> this starts a Claude Code Remote Control
session on the Mac, rooted in that project's directory (so its CLAUDE.md,
.claude/ settings and project MCP load exactly like the VS Code extension).
Each session is held in a detached tmux session so it survives the HTTP
request returning and any SSH/terminal closing.

This module is only the web tier: auth, routing, request framing, and the
/files byte-pushing. The work behind each route lives in rc_sessions (launch,
stop, create, what's live) and rc_share (what a path is allowed to reach); paths
and roots come from rc_config, the fork/worktree toggles from rc_settings. Refuses
to start without the token file.
"""

import contextlib
import hmac
import json
import mimetypes
import os
import socket
import sys
import threading
from http.server import ThreadingHTTPServer
from urllib.parse import parse_qs, quote, urlsplit

import rc_config as cfg
import rc_http
import rc_sessions
import rc_settings
import rc_share


def _is_files(path: str) -> bool:
    """The /files subtree, matched the same way by every verb — '/files' itself or
    anything under it, never a '/filesomething' sibling."""
    return path == "/files" or path.startswith("/files/")


class Handler(rc_http.SafeHandler):
    # HTTP/1.1 keep-alive so a chunked upload reuses ONE connection (a single TCP
    # slow-start) instead of a fresh handshake + slow-start per chunk — the difference
    # between ~line-rate and a per-chunk ramp. Every response sets Content-Length, which
    # is what makes persistent connections framable. timeout reaps idle kept connections.
    protocol_version = "HTTP/1.1"
    timeout = 60

    def _send(
        self,
        code: int,
        body: bytes,
        ctype: str = "text/html; charset=utf-8",
        set_cookie: bool = False,
        close: bool = False,
    ):
        # non-2xx is traced (log_message is silenced): path only, never the query, which
        # can carry ?token= into the world-readable log
        if code >= 400:
            cfg.log_event(
                "http", f"{self.command} {urlsplit(self.path).path}", str(code)
            )
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Cache-Control", "no-store")
        self.send_header("Referrer-Policy", "no-referrer")  # the URL can carry ?token=
        if set_cookie:
            self.send_header(
                "Set-Cookie",
                f"rc_token={cfg.TOKEN}; HttpOnly; SameSite=Strict; Path=/; "
                "Max-Age=31536000",
            )
        # a bail-out that never read the request body must end the connection, or that
        # unread body desyncs the next request on the socket
        if close:
            self.close_connection = True
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":  # a HEAD reply has headers only
            self.wfile.write(body)

    def end_headers(self):
        # advertise the close (set by close=, _guard_body, or a client Connection: close)
        # so the client won't try to reuse a socket we're about to drop.
        if self.close_connection:
            self.send_header("Connection", "close")
        super().end_headers()

    def _json(self, payload: dict):
        self._send(200, json.dumps(payload).encode(), "application/json")

    def _json_error(self, code: int, msg: str, close: bool = False, **extra):
        """A refusal the app can parse. Compact separators keep the wire bytes identical
        to the hand-written literals these eight sites used to carry."""
        body = json.dumps({"error": msg} | extra, separators=(",", ":")).encode()
        self._send(code, body, "application/json", close=close)

    def _authed(self, q: dict) -> bool:
        """Token via ?token= (first contact / bookmark) or the rc_token cookie set
        on that first load, so the token stays out of later request URLs and logs."""
        if not cfg.TOKEN:
            return False
        # bytes: compare_digest raises on a non-ASCII str, and one bad cookie beside the
        # token must not hide it, so the header is split by hand
        token = cfg.TOKEN.encode()
        if hmac.compare_digest(q.get("token", [""])[0].encode(), token):
            return True
        pairs = (c.partition("=") for c in self.headers.get("Cookie", "").split(";"))
        return any(
            k.strip() == "rc_token" and hmac.compare_digest(v.strip().encode(), token)
            for k, _, v in pairs
        )

    def _guard_body(self) -> None:
        """GET/HEAD/DELETE never read a request body; under keep-alive an unread body would
        desync the next request on the socket, so close the connection if one was sent."""
        if self.headers.get("Content-Length") or self.headers.get("Transfer-Encoding"):
            self.close_connection = True

    def do_GET(self):
        self._guard_body()
        u = urlsplit(self.path)
        q = parse_qs(u.query)
        if u.path == "/version":  # unauthenticated: leaks only a source hash, doubles
            return self._json(
                {"version": cfg.VERSION}
            )  # as the watchdog liveness probe
        if not self._authed(q):
            return self._send(403, b"forbidden")
        match u.path:
            case "/":
                return self._send(200, rc_sessions.page(), set_cookie=True)
            case "/status":
                return self._json(rc_sessions.status_payload())
            case "/create":
                return self._create(q.get("proj", [""])[0], q.get("model", [""])[0])
            case "/addroot":
                return self._addroot(q.get("path", [""])[0])
            case "/settings":
                return self._settings(q)
            case "/launch" | "/stop":
                return self._session_verb(u.path, q)
            case path if _is_files(path):
                return self._files(path)
            case _:
                self._send(404, b"not found")

    def _create(self, proj: str, want_model: str):
        """Make the project, then launch it on the picked model — one tap on the phone's
        "+ new" row. A bad model is refused before anything is made on disk."""
        if (model := rc_settings.resolve_model(want_model)) is None:
            cfg.log_event("create", proj, "failed")
            reason = rc_settings.unknown_model_reason(want_model)
            return self._json({"status": "failed", "proj": proj, "reason": reason})
        try:
            status, reason = rc_sessions.create(proj)
        except OSError as e:  # a name the disk refuses, a full disk
            status, reason = "failed", str(e)
        cfg.log_event("create", proj, status)
        payload = {"status": status, "proj": proj}
        if reason:
            payload["reason"] = reason
        # nothing launches for an existing project, as with /launch's "already"
        if status == "exists" and want_model:
            payload["note"] = "model not applied; the project already exists"
        if status == "created":
            lstatus, lreason = rc_sessions.launch(proj, model)
            cfg.log_event("launch", proj, lstatus)
            payload["launch"] = lstatus
            if lreason:
                payload["launch_reason"] = lreason
        return self._json(payload)

    def _addroot(self, path: str):
        """Register a project root at runtime (the '+ root' control), token-gated like every
        route. The candidate path rides in the query, so a refusal logs only the URL path,
        never the query — the dir stays out of the log the way the token does."""
        try:
            status, reason = cfg.add_root(path)
        except (OSError, ValueError) as e:  # an unreadable path, an embedded NUL
            status, reason = "failed", str(e)
        cfg.log_event("addroot", path.strip() or "-", status)
        payload = {"status": status}
        if reason:
            payload["reason"] = reason
        return self._json(payload)

    def _settings(self, q: dict):
        """Persist one launcher toggle (the settings switches): name=fork|worktree, on=0|1."""
        name = q.get("name", [""])[0]
        status, reason = rc_settings.set_toggle(name, q.get("on", [""])[0] == "1")
        cfg.log_event("settings", name or "-", status)
        payload = {"status": status}
        if reason:
            payload["reason"] = reason
        return self._json(payload)

    def _session_verb(self, path: str, q: dict):
        """/launch and /stop. On /stop, desk=1 is the ✕ on a desk-badged row (closes the
        user's desktop claude, an explicit-only action). Otherwise plain stop() closes the
        project's remote-control session however it was started — a launcher tmux session or
        an external `claude --remote-control` — so a legacy ext=1 is now redundant, not wrong."""
        proj = q.get("proj", [""])[0]
        if proj not in cfg.projects():
            return self._json_error(404, "unknown project")
        want_model = ""
        if path == "/stop":
            if q.get("desk", [""])[0] == "1":  # ✕ on a desk-badged row (desktop claude)
                status, reason = rc_sessions.desk_stop(proj)
            else:  # tmux or, failing that, an external RC session — never desk
                status, reason = rc_sessions.stop(proj)
        else:
            want_model = q.get("model", [""])[0]  # optional per-launch model; "" -> pin
            model = rc_settings.resolve_model(want_model)
            if model is None:  # never pass an unrecognized value through to argv
                status, reason = "failed", rc_settings.unknown_model_reason(want_model)
            else:
                status, reason = rc_sessions.launch(proj, model)
        cfg.log_event(path[1:], proj, status)
        if q.get("json", [""])[0] != "1":
            return self._send(200, rc_sessions.page())
        payload = {"status": status, "proj": proj}
        if status == "already":  # launch's reason IS the live kind (tmux|extrc|desk)
            payload["kind"] = reason
            if want_model:  # a live session's model is never changed by an "already"
                payload["note"] = "model not applied; /stop then /launch to switch"
        elif reason:
            payload["reason"] = reason
        return self._json(payload)

    def do_PUT(self):
        u = urlsplit(self.path)
        if not self._authed(parse_qs(u.query)):
            # PUT carries a body we won't read -> close
            return self._send(403, b"forbidden", close=True)
        if _is_files(u.path):
            return self._upload(u.path)
        self._send(404, b"not found", close=True)

    def do_DELETE(self):
        self._guard_body()
        u = urlsplit(self.path)
        if not self._authed(parse_qs(u.query)):
            return self._send(403, b"forbidden")
        if _is_files(u.path):
            return self._delete(u.path)
        self._send(404, b"not found")

    def do_HEAD(self):
        """Report how many bytes of a resumable upload are already on disk, so a client
        can resume from there: X-Rc-Have = size of the target's .rcpart (0 if none)."""
        self._guard_body()
        u = urlsplit(self.path)
        if not self._authed(parse_qs(u.query)):
            return self._send(403, b"forbidden")
        have = 0
        if _is_files(u.path):
            rel = u.path.removeprefix("/files")
            target, tmp = rc_share.part_paths(rel, self.headers.get("X-Rc-Id", ""))
            if target is not None:
                have = rc_share.resume_offset(tmp, target)
        self.send_response(200)
        self.send_header("X-Rc-Have", str(have))
        self.send_header("Content-Length", "0")
        self.send_header("Cache-Control", "no-store")
        self.end_headers()

    def _files(self, path: str):
        """Browse/download under SHARE, behind the same token gate.
        share_target() resolves '..' and symlink escapes away, so this can only
        reach files inside SHARE (never ~/projects or $HOME)."""
        rel = path.removeprefix("/files")
        target = rc_share.share_target(rel)
        if target is None:
            return self._send(404, b"not found")
        if os.path.isfile(target):
            return self._stream_file(target)
        if os.path.isdir(target) or target == cfg.SHARE:
            # set the cookie here too: loading /files directly (not via /) must still
            # authenticate the cookie-based upload/HEAD/download/delete requests it fires.
            return self._send(200, rc_share.share_page(target, rel), set_cookie=True)
        return self._send(404, b"not found")

    def _stream_file(self, target: str):
        try:
            f = open(target, "rb")  # noqa: SIM115 closed by the with below
        except OSError:
            return self._send(404, b"not found")
        with f, contextlib.suppress(BrokenPipeError, ConnectionResetError):
            ctype = mimetypes.guess_type(target)[0] or "application/octet-stream"
            size = os.fstat(
                f.fileno()
            ).st_size  # of the open file, so it is the one sent
            self.send_response(200)
            self.send_header("Content-Type", ctype)
            self.send_header("Content-Length", str(size))
            self.send_header(
                "Content-Disposition",
                f"inline; filename*=UTF-8''{quote(os.path.basename(target))}",
            )
            self.send_header("Cache-Control", "no-store")
            for name, value in rc_share.file_headers(ctype):
                self.send_header(name, value)
            self.end_headers()
            if not rc_share.send_exact(f, self.wfile, size):
                self.close_connection = True  # the file shrank under us

    def _upload(self, path: str):
        """Write or RESUME an upload into SHARE. Bytes stream into a .rcpart temp at
        X-Rc-Offset; the partial is KEPT across interruptions so a dropped upload
        resumes (via HEAD -> X-Rc-Have) instead of restarting. When the temp reaches
        X-Rc-Total it's atomically renamed to the final name. Confined like every path."""
        rel = path.removeprefix("/files")
        target, tmp = rc_share.part_paths(rel, self.headers.get("X-Rc-Id", ""))
        if target is None:
            return self._json_error(403, "bad target", close=True)
        folder = os.path.dirname(target)
        if not rc_share.within_share(folder) or not os.path.isdir(folder):
            return self._json_error(404, "no such folder", close=True)
        length = rc_http.uint(self.headers.get("Content-Length"), -1)
        if length is None or length < 0:
            return self._json_error(411, "length required", close=True)
        offset = rc_http.uint(self.headers.get("X-Rc-Offset"), 0)
        if offset is None:
            return self._json_error(400, "bad offset", close=True)
        total = rc_http.uint(self.headers.get("X-Rc-Total"), offset + length)
        if total is None or total <= 0 or total < offset:
            return self._json_error(400, "bad total", close=True)
        have = rc_share.have(tmp)
        if offset > have:  # gap: client is ahead of us — tell it what we actually have
            return self._json_error(409, "gap", close=True, have=have)
        remaining = self._drain_body(tmp, offset, length, target)
        # body not fully drained (drop or write error) — end the connection so its
        # leftover bytes can't be read as a next request
        if remaining:
            self.close_connection = True
        now = rc_share.have(tmp)
        if now >= total:
            rc_share.finalize(tmp, target)
            cfg.log_event("upload", os.path.relpath(target, cfg.SHARE), "ok")
            return self._json(
                {"ok": True, "done": True, "name": os.path.basename(target)}
            )
        with contextlib.suppress(OSError):
            self._json({"ok": True, "done": False, "have": now})

    def _drain_body(self, tmp: str, offset: int, length: int, target: str) -> int:
        """Stream length bytes of the request body into tmp at offset; returns how many
        bytes were NOT written. Single-writer assumption: one page sends one file at a time,
        so the .rcpart has no lock. Two clients resuming the same file at once (two tabs, phone
        and Mac) each truncate it to their own offset and can finalize a file with a gap while
        reporting done; a known gap, tracked in TODO.md, not reachable from a single page."""
        remaining = length
        try:
            with rc_share.open_temp(tmp) as f:
                f.seek(offset)
                f.truncate(offset)
                while remaining > 0 and (
                    chunk := self.rfile.read(min(65536, remaining))
                ):
                    f.write(chunk)
                    remaining -= len(chunk)
        except (ConnectionError, TimeoutError):
            pass  # link dropped/stalled mid-body: keep the partial for the next resume
        except (
            OSError
        ) as e:  # a real disk error (ENOSPC/EACCES): log it, keep the partial
            cfg.log_event("upload", os.path.basename(target), f"err {e}")
        return remaining

    def _delete(self, path: str):
        """Delete a file inside SHARE. Same confinement as read/write; only regular
        files (never the root, never a directory)."""
        target = rc_share.share_target(path.removeprefix("/files"))
        if target is None or target == cfg.SHARE or not os.path.isfile(target):
            return self._json_error(403, "bad target")
        os.unlink(target)
        cfg.log_event("delete", os.path.relpath(target, cfg.SHARE), "ok")
        self._json({"ok": True})

    def log_message(self, format: str, *args: object) -> None:
        pass  # access lines are logged by _send (>=400 only), not by http.server


class Server(ThreadingHTTPServer):
    def server_bind(self):
        # No Nagle: _send writes headers and body separately, and the body waited ~41 ms for
        # the client's delayed ACK on a reused connection. Set on the listener, which every
        # connection inherits: the stdlib's disable_nagle_algorithm sets it per connection,
        # and macOS refuses that once the client has hung up.
        self.socket.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, True)
        super().server_bind()

    def handle_error(self, request, client_address):
        # a client RST / dropped connection mid-request is normal on a lossy link (Starlink):
        # keep it out of the error log (which never rotates). Only real errors get a traceback.
        if not isinstance(sys.exc_info()[1], (ConnectionError, BrokenPipeError)):
            super().handle_error(request, client_address)


if __name__ == "__main__":
    if not cfg.TOKEN:
        raise SystemExit(
            "no launcher token: run install.sh (writes ~/.config/rc-launcher/token)"
        )
    print(
        f"rc-launcher on {cfg.BIND}:{cfg.PORT} parent={cfg.PARENT} spawn={rc_settings.spawn()}"
    )
    threading.Thread(target=rc_share.sweep_loop, daemon=True).start()
    Server((cfg.BIND, cfg.PORT), Handler).serve_forever()
