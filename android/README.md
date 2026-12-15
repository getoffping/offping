# OffPing Gateway (Android companion app)

Replaces SMS Gateway for Android and MacroDroid on the gateway phone. Design: [docs/COMPANION_APP.md](../docs/COMPANION_APP.md).
Status: **milestone 2 (app MVP) built and tested on the computer; not yet installed on a phone.**

- Receives every SMS (also while the app is closed), keeps it in a small private queue and pushes it to the OffPing
  server at once over HTTPS pinned to the server's certificate; the queue empties only when the server confirms.
- Long-polls the server for replies and sends them (long texts in parts), reporting sent / delivered / failed.
- Owner commands by SMS, never sent to the AI: `STATUS` and `FIX` (any case, extra spaces allowed).
- Texts you when the server has been unreachable for 15 minutes (and when it's back), and at low battery.
- Daily SMS cap (150), heartbeat every minute, starts at boot.
- Kotlin and Android's own APIs only: **no third-party libraries** in the app. Permissions: receive and send SMS,
  network, start at boot, one notification, battery exemption. App data is excluded from backups and device transfer.

## Release signing

Release APKs are signed with OffPing's own key when `~/.config/offping-android/keystore.properties` exists (or
`OFFPING_KEYSTORE` names one). The key and its password never go into git. **Backup (2026-12-14): Apple Passwords, entry "OffPing app signing key"** (the folder zipped, base64 text in Notes;
restore: copy the note, `pbpaste | base64 -D > key.zip`, unzip into `~/`). **Back the folder up**: Android only
installs an update signed with the same key, so a lost key means every user must uninstall and set up again.
App ID: `io.github.getoffping.gateway`.

## Build and test (on the Mac)

```bash
brew install openjdk@17          # once; the Gradle wrapper downloads Gradle itself
cd android && JAVA_HOME=/opt/homebrew/opt/openjdk@17 ./gradlew assembleDebug test lintDebug
```

The APK is `android/app/build/outputs/apk/debug/app-debug.apk`. The SDK path is in `android/local.properties`
(`sdk.dir=/opt/homebrew/share/android-commandlinetools`, not in git).

Live test of the app's network code against the real Go server in companion mode (temporary folder, 127.0.0.1 only,
fake number, local Ollama; never touches the gateway phone):

```bash
OLLAMA_MODEL=qwen3.8-4b-distill:latest android/tools/live-test.sh
```

## Install on the gateway phone

1. USB debugging on, then `adb install -r android/app/build/outputs/apk/debug/app-debug.apk`.
2. Open the app: **Allow SMS** (if Android says it's restricted: App info → ⋮ → Allow restricted settings).
3. On the server: `offping pair` (addresses from `PHONE_LISTEN`, home Wi-Fi first); paste the line in the app; enter
   your number(s).
4. **Allow running in the background**; on ColorOS also Auto launch and lock in Recents.
5. Server: `GATEWAY_MODE=companion`, `PHONE_LISTEN=<home address>,<Tailscale address>` in `.env`, restart OffPing. SMS Gateway stays
   installed as the rollback (switch `GATEWAY_MODE` back).
