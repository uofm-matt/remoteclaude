# Signing in with Google instead of pasting a token

Proposed and built 2026-12-26: one real sign-in to see what Google answers, the server, the app.

## The idea

The phone makes its own device token and signs in with Google at home. The Go server checks
Google's answer itself and turns that token on for 90 days. After that nothing changes: the token
goes in `Authorization: Bearer` on every call, and Google is not asked again until the next
sign-in.

There is no new server, nothing is hosted, and pasting a token stays as the way in when Google
cannot be reached.

## What a person sees

- **First time.** At home with Tailscale off, tap "Sign in with Google" and pick the account.
- **Every day.** Nothing. It works with Google or the internet down.
- **Every 90 days.** For the last 30 days the app offers "Sign in again". It is the same tap, at
  home. If the date passes while away, the ways back are going home, or `rcgo token new` over SSH.
- **New phone.** The same as the first time.
- **Lost phone.** `rcgo token revoke ID` over SSH, and sign the phone out in the Google account.
  A token is a shell, so whoever used it may have left another way in. The RUNBOOK needs a short
  list: revoke, close every session, look at `authorized_keys` and the LaunchAgents.

## The sign-in, step by step

1. The app makes a token: `rcd_` and 32 random bytes.
2. `GET /api/v1/pairing`, with that token as the bearer. The answer is `google_client_id` and
   `challenge`, a time signed by the server and good for 5 minutes. Asking stores nothing.
3. The app asks Google for an ID token through Android's Credential Manager. The nonce is
   `base64url(SHA-256(cert + "\n" + challenge + "\n" + hash))` without padding, where `cert` and
   `hash` are the SHA-256 in lowercase hex of the certificate the server showed (DER) and of the
   token. One worked example is a test on both sides, so they cannot drift.
4. `POST /api/v1/pairing` with `challenge`, `id_token` and `name`. The server checks that
   - the request comes from the home network,
   - it signed the challenge itself, under 5 minutes ago,
   - the ID token is RS256, signed with one of Google's current keys, and inside its times,
   - `iss` is Google, `aud` is our web client and `azp` is our Android client,
   - the nonce fits the server's own certificate, the challenge and the token,
   - `sub` is the owner. The first sign-in from the Gmail address given at setup fixes it, and
     the address is not looked at again,
   - the token is not one that has ended.
5. Under a file lock, which `rcgo token` takes as well, it stores the token's hash, its name and
   the date. A token ends 90 days after that date.

`sub` is the check that counts. Google signs service-account tokens for any `aud` their owner
asks for, so a good signature and the right `aud` prove nothing alone.

**There is one way in, and it only adds.** Signing in again is a new token through the same two
calls. The app then ends the old one with `DELETE /api/v1/pairing`, which ends the token that
asks. "Pair again" in the app uses it as well; today that leaves the old token working.

**A token that has ended stays on the list as ended,** so nothing can bring it back. Its hash moves
to another member, so a server from before this change does not find it either.

**Every token ends after 90 days,** the ones made by hand and the ones made before this change as
well. The date is worked out from `created`, which every entry has, so nothing has to be converted.

| Call | Status | Meaning |
|---|---|---|
| `GET /pairing` | 200 | here is a challenge |
| | 401 | not a token this server would take, or Google is not set up. The app shows the paste form |
| | 403 | not on the home network |
| | 404 | Google is not set up (told only to a token that works) |
| | 409 | the computer cannot reach Google |
| `POST /pairing` | 204 | this token works. Also when sent again, from anywhere |
| | 400 | the body does not fit |
| | 401, 404 | as above |
| | 403 | not the owner's sign-in, or no longer on the home network |
| | 409 | start again: too old, the token has ended, Google cannot be reached, or a clock is wrong |
| | 507 | the list cannot be written |
| `DELETE /pairing` | 204 | this token has ended |

An unknown token gets past the 401 on this one path only, for GET and POST, only in the exact form
of step 1, and only when Google is set up.

## The computer itself

Decided 2026-12-26: one way in for everything, so a script or a Claude session on the computer signs
in with Google too, once every 90 days, with `rcgo login`. It is steps 1 to 5 with a browser in
place of the app:

- Google's answer comes back to a port on `127.0.0.1` that is open only meanwhile. It holds a code,
  which is worth nothing without a value the command kept to itself (PKCE), and a page that calls
  the port without the right `state` gets a 404.
- The client is one of the type Desktop app, so `aud` and `azp` are both that client. The server
  takes the two as a pair: half of a phone's sign-in and half of a computer's do not add up.
- **It counts from the computer itself only.** Google names the Android client for our app alone, but
  any program anywhere can ask with a desktop client. So the home network is no help here, and
  loopback is the rule.
- The token is ended if it cannot be saved or if the server's answer is lost twice, and Ctrl-C waits
  for that. The one from before is ended once it is replaced.

It adds no protection against what runs on the computer as its owner. That can run `rcgo token new`
or write `devices.json`. What it gives is one kind of token everywhere, which ends and can be revoked.

**A real sign-in, 2026-12-26,** with a scratch script: `aud` and `azp` are the desktop client, the
nonce comes back as sent, `email_verified` is `true`, and any port on `127.0.0.1` will do without
naming it to Google first. Google's page calls the client's secret optional. It is not: without it
the answer was `client_secret is missing`. The same page says a desktop app cannot keep a secret, so
nothing here counts on it. A refresh token comes along unasked and is dropped.

## Why only at home

The way into the house may hang on the same Google account, since Tailscale can use Google as its
login too. Then a taken-over account alone would be a shell from anywhere. With this rule it also
needs a foothold in the house.

"Home" is a range of IPv4 addresses set by hand, less the ones named as not home: the router, which
speaks for every remote device if it translates addresses, and any host that is only bridged in. A
caller over IPv6 is refused. It means any device in the house, not the owner's. It narrows who can
try. Google says who it is.

## What is stored where

| Where | What |
|---|---|
| `google.json`, written by `rcgo google set` | the client ids, the Gmail address, the home range, and the desktop client's secret, which protects nothing ("The computer itself") |
| `devices.json`, written by the server and `rcgo token` | the owner's `sub` and the address it was set for; per token its hash, name, date, and whether it has ended |
| the phone | the token, sealed by the Keystore, as today |
| `login-token`, written by `rcgo login` | the computer's own token, in a file only its owner can read |

**Settings stay where they are.** Fork, worktree, the model and the roots describe one computer
and are no use while it is off, so a hosted copy gains nothing. A second computer runs its own
server with its own settings and a copy of `google.json`, and the phone signs in once to each.
Neither needs the other or a hub. The app holds one server today, so that is an app change of its
own.

## What was tried

A scratch copy of `go/` with the three calls and `rcgo token` on the lock: 415 lines in two new
files, the standard library only. The existing Go tests pass with it. Its own tests refuse twelve
kinds of forged or misused sign-in, and with each of ten guards taken out in turn a test fails.
Step 1 is that copy, with `Status.token_expires_at` and `rcgo google set` added.

Two earlier versions were broken by reviewers, and the attacks are now tests:

- Renewing from anywhere brought a revoked phone back in 20 of 20 tries. So nothing renews.
- Remembering used sign-ins in memory missed a second one for the same token. So a token that has
  ended stays on file.
- `rcgo token` wrote the list without the lock, so a revoke could be lost. So everything takes it.
- A second computer could pass a sign-in on and get a shell on the first. Naming the server in the
  nonce stopped that only while no two shared a name. So the nonce holds the certificate.

**A real sign-in, 2026-12-26,** with a throwaway app on a phone with Android's Credential Manager:

| Claim | What came back |
|---|---|
| `alg` | `RS256` |
| `iss` | `https://accounts.google.com` |
| `aud` | the web client |
| `azp` | the Android client, which Google's page only says "may be the case" |
| `nonce` | as sent, 43 characters |
| `sub` | text, 21 characters |
| `email_verified` | `true`, not text |
| `iat`, `exp` | whole numbers, 3600 seconds apart |

**Not tried:** checking the signature of a real token. The throwaway app only read it.

## Threats

- **Stolen unlocked phone.** Not fixed. It is a shell until the token is revoked.
- **A token copied off the phone.** It works until revoked, or for 90 days at most, because signing
  in again makes a new one. The APK is a release build, so a cable does not open the app's data.
- **Another app on the phone.** Google should name our Android client in `azp` only for our package
  name and signing certificate. In step 0 it named ours. That it refuses another app was not tried.
  It makes the signing key in GitHub Actions part of the login.
- **Someone in the house.** They can get a challenge, which is no use without the owner's account.
  The old routes over plain HTTP with the shared token stay the weaker door. See below.
- **A session on the computer.** Not fixed. It can run `rcgo token new`, as today.

## Building it

0. **One real sign-in first.** Done 2026-12-26, see "What was tried". The app itself has its own
   Android client in the same project, because a client is for one package name. Google asks for the
   APK's signing SHA-1, which `apksigner verify --print-certs` prints.
1. **Server.** Built 2026-12-26. End dates; the file lock; the three calls; `Status.token_expires_at`; `rcgo google
   set`. The contract suite signs with a test key, which the server takes only on a loopback
   address.
2. **App.** Built 2026-12-26. The button, with pasting below it; "Sign in again", which keeps queued transfers; a
   release build signed with the same key. New libraries: `androidx.credentials` 1.6.0 with its
   Play services part, and `googleid` 1.2.1. `gradle/verification-metadata.xml` has to be written
   again on Linux before anything builds. CI uses a stand-in for Google's sheet.

The Google project is of type Personal. It lets in only the account that made it, needs no review
and has no 7-day limit. The type cannot be changed afterwards. It works with an Android client. It
can be chosen only on [its own page](https://console.cloud.google.com/auth/overview/personal),
which makes a new project for it, so a project made beforehand is of no use.

Google deletes a client that goes unused for six months. Signing in every 90 days prevents that.

## Beside this, and more urgent

The shared token of the old pages opens everything, crossed the network in plain HTTP, and sits in
a cookie that browsers also send to any other web server on the same address. Google sign-in does
not touch it. So since 2026-12-26 the old pages answer on the computer itself only, unless
`RC_LAUNCHER_BIND` says otherwise, and the HTTPS port has none of them. A token that was in use
before then has crossed the network and should be replaced.

## Rejected

- **Tailscale's identity as the login.** The computer runs no Tailscale, and behind a subnet router
  it sees an address, not a person. A proxy that knows would read the traffic.
- **A login server for the app** (Authelia, Pocket ID, Keycloak). It would be one more machine that
  can open a shell here, and one more to patch.
- **Passkeys straight to this server.** They need a public file on a domain, and a first pairing
  step anyway.
- **A hosted store for settings.** See above.
- **A fingerprint before each launch, a phone list in the app, a push for a new phone.** Not asked
  for. The first would be the best answer to a stolen unlocked phone.

## Decided 2026-12-26

1. A phone pairs only at home. Otherwise a taken-over Google account is probably a shell from
   anywhere.
2. The old pages answer on the computer only, now that v1 has roots and closing an outside
   session (`README.md`, decisions 7 and 8).
3. Step 0 comes first, with a throwaway app that is not in this repo.

The 90 days stand as recommended.

## Sources

Read on 2026-12-26:
[user types and the 7-day limit](https://support.google.com/cloud/answer/15549945),
[clients, SHA-1 and deletion](https://support.google.com/cloud/answer/15549257),
[ID token claims](https://developers.google.com/identity/openid-connect/openid-connect),
[checking an ID token](https://developers.google.com/identity/gsi/web/guides/verify-google-id-token),
[token types and who picks the audience](https://docs.cloud.google.com/docs/authentication/token-types),
[Credential Manager](https://developer.android.com/identity/sign-in/credential-manager-siwg-implementation).
