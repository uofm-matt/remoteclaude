# The launcher's API

Two OpenAPI 3.0.3 documents:

- `current.yaml` is what the launcher answers today. It is frozen, and a test suite holds the
  running server to it.
- `v1.yaml` is the draft for a native app, under `/api/v1`. Only the Go server (`go/`) answers it,
  on its HTTPS port; the Python launcher does not.

## Running v1

v1 is served over HTTPS only, with a certificate from a private CA made on the computer:

```
rcgo cert <lan-ip> <name>.local    # every address and name clients will use
```

That writes `ca.pem`, `ca.key` and `server.pem` in `~/.config/rc-launcher/tls` (`RC_TLS_DIR`), and
the server then answers on port 8788 (`RC_TLS_PORT`) as well as the plain one. Only v1 and
`/version` are there, and the plain one is on this computer only. Install `ca.pem` on
each client; the other two files never leave the computer. The CA can vouch only for TLS servers at
the hosts it was made with, at names under them, and at this computer's own loopback address, so its key is no use for posing as another
site. A new address means a new CA on every client: delete the folder and start again.

A server that was started before there was a certificate needs a restart to open the HTTPS port.
With one, it refuses to start at all if the certificate cannot be used or the port is taken, so
the old routes are down too until that is fixed.

The server certificate lasts 800 days, because Apple refuses more than 825. Run the same command
to renew it. The CA stays, and the running server picks the new certificate up by itself. Nothing
warns before it runs out.

To trust it on a Mac, for TLS only:

```
security add-trusted-cert -r trustRoot -p ssl -k ~/Library/Keychains/login.keychain-db ~/.config/rc-launcher/tls/ca.pem
```

Firefox and its relatives may use a certificate store of their own; import `ca.pem` in their settings.
The Android app gets it at build time (`android/README.md`).

On macOS `./install.sh --https` builds the server and keeps it running beside the launcher
(RUNBOOK, "HTTPS for the Android app").

HTTP/2 is off, because the contract suite speaks only HTTP/1.1.

A device token is made on the computer and shown once; the server keeps only its hash in
`devices.json` beside the launcher token (`RC_DEVICE_TOKENS_FILE`), read on every request:

```
rcgo token new phone    # prints the token
rcgo token list
rcgo token revoke ID
```

A token ends 90 days after it was made. A phone can also get one by signing in with Google, once
`rcgo google set` has been run (`login.md`, and RUNBOOK, "Signing a phone in with Google"). The
computer itself gets one with `rcgo login`, in the same way (RUNBOOK, "Signing this computer in").

## Testing a server against `current.yaml` and `v1.yaml`

```
uv run --no-project --python 3.14 --with openapi-spec-validator python -m unittest tests.contract.test_current
```

`tests.contract.test_v1` does the same for `v1.yaml`. It skips itself for the Python launcher, which has
no `/api/v1`, and never for a server named as below.
Each takes 10 to 25 seconds. `tests/contract/world.py` starts the server in a sealed world: its
own HOME, token, projects, share and tmux socket, and a stand-in `claude`. Real sessions are
out of reach. It runs on macOS and Linux, and needs `tmux`, `git` and `openssl`.

To test another server, such as a Go one, name its command:

```
RC_CONTRACT_CMD="/path/to/server --flag" uv run ...
```

`RC_GOOGLE_KEYS_URL` is one of them: the tests sign with a key of their own, and a server takes it
from a loopback address only. That server has to read the `RC_*` variables `world.py` sets, serve in the foreground, and
drive the same `tmux` and `claude`. For v1 it serves HTTPS on `RC_TLS_PORT` with the certificate and
key in `RC_TLS_DIR/server.pem`: TLS 1.3 and HTTP/1.1 only, reading the file again when it is replaced.
Everything else about it is free.

Each answer is checked against the document: status, type, required headers and body. Every
answer the document lists must also have been seen, so neither can drift from the other. The
rules no schema can say are written out in `test_current.py`. What a new server may do
differently is listed at the top of `current.yaml`.

## v1: the decisions

**One read, plain verbs.** `getStatus` returns everything the launcher screen shows. Launch,
stop and create are POSTs that say `{changed, project}`, so each is safe to repeat and one app
function updates the row. Today they are GETs, which any prefetch can fire.

**The status says it all.** 2xx is "it is as you asked". Every operation gives each other
status one meaning, and the body is `{"detail": "..."}` for a person. Expected failures are
400, 401, 403, 404, 409 or 507. A 500 is always a bug, so a test can refuse every one. Today a
failed launch is a 200.

**One token per device, in `Authorization: Bearer`.** Never a cookie or an address. A web page
cannot send it, it does not land in logs, and one phone can be revoked alone. A command on the
computer makes, lists and revokes them, and the server keeps only a hash in a 0600 file it
reads on each request. No route makes a token. `finishPairing` turns on one the phone made, for the
owner's Google sign-in on the home network and nobody else. A session a token starts runs as the
user and can run that command, so a stolen token can end up minting another. There are no lesser
scopes: any token starts sessions, which run code. Every token ends after 90 days, and a revoked one
stops working at the next request.

**A stop names what it closes.** `kind` is required, so a desk session is only closed by a
request that says `desk`.

**Uploads only grow.** An upload is its path, size and key, sent every time, so nothing has to
be remembered across a restart except the partial file. The offset must equal what the server
holds, and the newest PUT takes over. Two clients can no longer finish a file with a gap, and a
PUT that the HTTP library resends cannot throw progress away.

**File paths go in the query.** They hold slashes, and OpenAPI has no path parameter that can.
Generated Go servers answer a 404 to a literal slash, and the two Kotlin libraries encode it
differently.

**Downloads are always `application/octet-stream`.** Today the type comes from a table on the
computer, so the same file differs between macOS and a bare Ubuntu. The app picks a viewer from
the name.

**OpenAPI 3.0.3, not 3.1.** The Kotlin generator calls 3.1 beta, and with 3.1's own form for
raw bytes it drops the file argument without a warning. v1 uses nothing newer.

Left out, because no screen needs them yet: a device list, error codes, ETags, server-sent
events, scopes. All but the first can come later without breaking a client. Byte ranges are also left out, so a download that drops starts again. That is wrong for
multi-gigabyte files on a bad link. Adding Range later means a `Last-Modified` or ETag check,
which `downloadFile` already carries the first of.

## From today's routes to v1

| Today | v1 |
|---|---|
| `GET /status`, and the data in the page | `GET /status` |
| `GET /launch` | `POST /launch` |
| `GET /stop`, `GET /stop?desk=1` | `POST /stop` with a `kind` |
| `GET /create` | `POST /projects`, then `POST /launch` |
| `GET /addroot` | `GET`, `POST` and `DELETE /roots`, within the folders set on the computer |
| `GET /settings` | `PUT /settings`, both switches at once |
| `GET /files/<folder>`, a page | `GET /folder` |
| `GET`, `DELETE /files/<file>` | `GET`, `DELETE /file` |
| `HEAD`, `PUT /files/<file>` with `X-Rc-*` | `GET`, `PUT /upload` |
| `rcgo token new` on the computer | the same, or `GET` and `POST /pairing`; `DELETE /pairing` ends the token that asks |
| `GET /version` | stays as it is, for the watchdog |

## Growing v1

A new operation, optional request member, answer member or enum value in an answer is allowed.
Removing or renaming, a new required member, a tighter limit or a new meaning for a status needs
v2. Clients must accept unknown members and enum values, so the Kotlin client is generated with
`enumUnknownDefaultCase=true`. The server refuses unknown request members, so it is updated
before the app.

## Building it

1. The shared code first has to keep promises v1 makes and today's code does not:
   - A slow login check must not hold up the status (still open; a cold check can take 15 s).
   - Done 2026-12-23: one bad state file, or a login answer that is not a JSON object, no
     longer fails the status; a file is opened first, its size taken from the open file,
     exactly that many bytes sent, and the connection closed if it ends short; launches of one
     project take turns under one lock, so a second tap gets `already`. Still open: stops
     taking turns too, and `starting` in the status needs a record of launches in flight.
   - Delete in a folder that cannot be written answers 403, not a 500.
   - Names ending in `.rcpart` are refused in every letter case, and partials do not pile up.
     A partial for one path is replaced by the next one, and old ones are dropped.
2. v1 goes in its own module with its own token check, on the HTTPS port. Today's routes are not
   touched. Both sides call the same session and share functions, so the share's boundary stays
   in one place.
3. Done 2026-12-25: the app is native and uses v1 for everything, and its web view is gone.
4. Each old route goes once its known clients have moved and no request for it has come in 30
   days. The log records only changes and failures, so first add a per-route count. A script
   that only reads `/status` leaves no trace today.

Generated servers need work at the edges. From memory, not checked here, `oapi-codegen` answers
bad input as plain text rather than a Problem and does not enforce patterns or lengths unless
its validator middleware is added. The statements about generators in this file (that Kotlin
labels OpenAPI 3.1 beta and drops the file argument of a 3.1 binary body, that Go's mux answers
404 for a literal slash in a path parameter) came from the design round's own runs. Re-run them
against the versions chosen before relying on them.

## Open decisions

1. Decided 2026-12-24: HTTPS ends in the server itself, with a private CA. The computer runs no
   VPN client (RUNBOOK.md says why), and nothing between it and the phone can read the traffic.
2. Decided 2026-12-24: v1 answers HTTPS only. Over plain HTTP every path is a 403.
3. Whether the web pages stay for desktop browsers once the app is native.
4. Whether scripts move to v1 with tokens of their own. `/launch`, `/stop` and `/status` cannot go
   before they do.
5. Decided 2026-12-25: the app takes libraries. OkHttp and kotlinx-serialization for the
   API client, Jetpack Compose for the screens, and Conscrypt, because Android's own TLS
   has no post-quantum key exchange yet on current phones.
6. Which models the picker shows. Recommended: every short name the server knows.
7. Decided 2026-12-24: `/roots` is not in v1. A token holder could list folder names, git branch
   and dirty state of any readable directory, and nothing removes a root. Changed 2026-12-26: it is,
   for the folders right inside those named in `RC_ROOT_PARENTS`. The server offers them and takes
   back only what it offered, so a client's own path is never looked at. It can remove what it
   could add and nothing else. Without the setting there is nothing to add.
8. Decided 2026-12-24: `external` cannot be stopped through v1. Closing one kills a process found by
   scan, and a reused process id could be killed. Changed 2026-12-26: it can. The Go server now
   compares the process's start time with the one the scan saw before each signal, for `desk` too.
9. Whether tokens get an optional `expires_at` before the first one is issued. Recommended. (The
   other half, plain HTTP, is settled by 2.)
