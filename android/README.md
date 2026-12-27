# Remote Control — Android app

A native app for the Go server's v1 API (`api/v1.yaml`), over HTTPS only. It lists the
projects, starts and closes sessions, creates projects, and moves files to and from
`~/rc-share` in the background. Until 2026-12-25 it was a web view around the launcher's page.

It needs the Go server with a certificate (`./install.sh --https`, see `RUNBOOK.md`). It does
not talk to the Python launcher, whose web page stays as it is for browsers.

## What is where

- `Server.kt`: the sixteen requests. `Pairing.kt`, `PairingStore.kt`: the address and the device
  token, which is encrypted with a key that never leaves the phone's Keystore.
- `SignIn.kt`: signing in with Google (`api/login.md`). The phone makes the token, and Google's
  answer makes the computer turn it on.
- `PhoneTls.kt`: TLS by the Conscrypt in the app, because the one in today's phones does not
  offer the post-quantum key exchange X25519MLKEM768. Android's own trust rules still decide
  which certificate is good.
- `LauncherScreen.kt`, `FilesScreen.kt` and `PairScreen.kt` draw; the `...ViewModel.kt` files
  ask the server; the `...Model.kt` files hold the rules that have no Android in them.
- `TransferService.kt`, `FileMover.kt`, `Transfers.kt`: uploads and downloads. One queue in a
  foreground service, so leaving the app or locking the phone does not stop them. An upload
  goes on after a lost connection from what the server holds; a download starts again.
  An upload gives up after eight tries in a row that bring nothing, about two minutes, and a
  download after eight tries.
- `UploadActivity.kt`: the share target. **Share → Remote Control** in any app sends files to
  the top of `~/rc-share`.

## Sideload from CI (no Android toolchain)

The `Android APK` GitHub Actions workflow builds the APK on every push that
touches the app, so you never need the SDK on the Mac. With the phone plugged in and
USB debugging on, `sideload.sh` pulls the newest build and installs it:

    ./android/sideload.sh            # install the newest build of main (waits if still building)
    ./android/sideload.sh --build    # build main anew first, then install
    ./android/sideload.sh --watch    # loop: auto-install each new build as it lands (Ctrl-C to stop)
    ./android/sideload.sh --local app.apk   # install a local APK, skip CI

Builds are signed with a **stable key** (the `KEYSTORE_*` Actions secrets), so
`sideload.sh` updates in place with `adb install -r` — your home-screen icon and app
data survive every update. Only a change of the signing key forces a one-time
uninstall+reinstall (after which the icon needs re-adding once). Needs `adb` and `gh`.

Set the signing secrets up once:

    keytool -genkeypair -keystore rc.keystore -storetype PKCS12 -alias rc \
      -keyalg RSA -keysize 2048 -validity 10000 -dname CN=remoteclaude
    gh secret set KEYSTORE_B64  -R <you>/remoteclaude --body "$(base64 -i rc.keystore | tr -d '\n')"
    gh secret set KEYSTORE_PASS -R <you>/remoteclaude --body '<the store password>'
    gh secret set KEY_ALIAS     -R <you>/remoteclaude --body rc

On first launch the app offers to add itself to the home screen — tap **Add**. After
that, in-place updates keep it there.

## Build

Needs the Android SDK 37.1, JDK 17, and Gradle 9.9.4 (AGP 9.5). Easiest path is Android
Studio.

- **Android Studio:** File → Open → this `android/` folder, let it sync (it provides
  the Gradle wrapper and writes `local.properties` with your SDK path), then Run, or
  Build → Build APK(s).
- **Command line:** the Gradle wrapper jar isn't committed (it's a binary). Generate
  it once, then build:
  ```sh
  cd android
  gradle wrapper            # one-time, needs a system Gradle >= 9.6
  ./gradlew assembleDebug
  ```
  APK lands at `app/build/outputs/apk/debug/app-debug.apk`. Signing in with Google works only in an
  APK signed with the key that Google knows, so not in this one.
- **After changing a dependency:** `gradle/verification-metadata.xml` holds the checksum of
  every library and plugin, and a build stops at one it does not list. Write them again on
  Linux, which is where CI builds, and read the diff. The empty Gradle home matters: a filled
  one leaves out files that a clean machine still has to fetch.
  ```sh
  gradle -g "$(mktemp -d)" --write-verification-metadata sha256 testDebugUnitTest assembleDebug assembleRelease assembleDebugAndroidTest
  ```
  On a Mac or Windows the build also needs that system's own `aapt2`, which the list does not
  have. Run the same command there first, and do not commit the result.

### Tests

- `./android/contract-test.sh`: the JVM tests, with `Server.kt` talking to a real Go server in
  the contract suite's sealed world. `ServerAnswersTest` covers answers that server never gives.
- `./android/device-test.sh`: the whole app on an emulator against such a server, screens
  included, with `tests/contract/google.py` in Google's place. It replaces and then removes the app on the connected device, so never run it with
  your own phone plugged in.

CI runs both, the second on Android 10 and 16, also when only `api/v1.yaml` or `go/` changes.
Each build generates the Kotlin types from `api/v1.yaml` (`generateTypes` in
`app/build.gradle.kts`), so nothing generated is checked in.

`minSdk` is 29 (Android 10), which lets downloads be saved without asking for a permission.

## Install

No Play Store. Sideload the APK:

- `adb install app/build/outputs/apk/debug/app-debug.apk`, or
- transfer the APK to the phone and tap it (enable "install unknown apps" for your
  file manager when prompted).

CI APKs are signed with the stable keystore (the `KEYSTORE_*` Actions secrets). To update
in place you must keep signing with the **same** keystore — a differently-signed APK won't
install over the old one (uninstall first, which loses the pairing).

## First run

Check the address (`https://<mac-lan-ip>:8788`) and tap **Sign in with Google**, at home and with
Tailscale off. The computer has to be set up for it once (`RUNBOOK.md`, "Signing a phone in with
Google"). Without that, run `~/.local/bin/rcgo token new phone` on the computer, which prints a
token once, and paste it.

Either way it lasts 90 days. In the last 30 the app offers **Sign in again**, and transfers go on
meanwhile.

An app that was a web view offers the address it used before, and forgets the launcher's token
at its first start. `rcgo token list` shows the devices and `rcgo token revoke` ends one; the
app then says so and offers to sign in again. **settings → Pair again** leaves the computer and ends
this phone's token there.

CI APKs hold no token: this repo is public and any logged-in GitHub user can download workflow
artifacts. A CI step fails the build if a token field or secret ever comes back.

Reach the Mac the same way the web page does: same LAN, or a Tailscale subnet route to its LAN
address. The Mac still runs no Tailscale.

## Notes

- Two repo *variables* shape the build. `RC_HOST` is the address the pairing screen offers:
  `gh variable set RC_HOST --body "https://<mac-lan-ip>:8788"`. `RC_CA_PEM` is the private CA:
  `gh variable set RC_CA_PEM < ~/.config/rc-launcher/tls/ca.pem` (made by `rcgo cert`, see
  `api/README.md`). A build then trusts that CA and no other. `ca.pem` is public; never set the
  variable from `ca.key` or `server.pem`.
- The app targets SDK 34 on purpose. 35 limits background transfers to 6 hours a day, and 37
  asks before the app may reach the local network.
- CI's APK is a release build, so nobody with a cable can read the app's data out of it.
- Libraries: Jetpack Compose, OkHttp, kotlinx-serialization, Conscrypt, and for signing in
  Credential Manager and Google's `googleid`. The launcher itself
  stays stdlib-only.
