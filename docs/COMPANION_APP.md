# OffPing companion app: design

Status: **milestones 1 (server side) and 2 (app MVP) done 2026-12-13**; the app is not installed on a phone yet (milestone 3). Code: [`android/`](../android/README.md). Replaces two outside apps on the gateway phone: **SMS Gateway for
Android** (the SMS API) and **MacroDroid** (`FIX` / `STATUS` by SMS, alerts). See the dependency table in
[ARCHITECTURE](ARCHITECTURE.md#dependencies-reviewed-2026-12-13) and the kit roadmap in [TODO](TODO.md).

## Goals

1. **No listening port on the phone.** Today the phone runs an HTTP server on port 8080 that the server polls. The
   app instead connects *out* to the OffPing server, so nothing on the phone can be reached from Wi-Fi or mobile data.
2. **Instant and lossless.** A received SMS is pushed to the server the moment Android delivers it (no 5-second
   polling) and stays queued on the phone until the server confirms it, also while the server is asleep or offline.
3. **The phone knows when the server is gone** (and the server knows when the phone is gone), and the owner can
   still ask `STATUS` / `FIX` by plain SMS. MacroDroid is no longer needed.
4. **Minimal permissions:** receive SMS, send SMS, network, run at boot, one notification. No contacts, storage,
   location or accessibility.
5. **Sideloaded APK**, no Play Store, no account, no cloud service. SMS Gateway stays installed as the fallback until
   the app has proven itself.

## Architecture

```text
 owner's phone --SMS--> gateway phone [OffPing app] --HTTPS (pinned) over Tailscale or LAN--> offping server
                                      ^  pushes received SMS           |  long-poll: replies to send
                                      '-- sends replies <--------------'
```

- The server gets a second gateway backend in Go: `GATEWAY_MODE=companion` (default stays `smsgateway`). The rest of
  the bridge (routing, tags, AI backends) is unchanged; only the "read inbox / send SMS" layer is swapped. The two
  backends sit behind one Go interface, so tests run the same end-to-end suite against both.
- The server listens only on the addresses given in `PHONE_LISTEN` (e.g. its home and Tailscale IPs), never
  `0.0.0.0`. An address that isn't up yet (Wi-Fi or Tailscale still starting after boot) is retried every 30 s while
  the others work. `offping status` shows which address the app uses.
- With both addresses the app uses home Wi-Fi first and Tailscale only when it's away; on the same Wi-Fi it works
  without Tailscale, and then without internet too.

## Protocol (version 1)

All requests carry `Authorization: Bearer <device token>`; TLS with a self-signed server certificate whose SHA-256
fingerprint the app pins at pairing (encrypted on plain LAN too, no certificate authority needed).

| Call | Direction | Purpose |
|---|---|---|
| `POST /v1/phone/hello` | phone → server | App version, battery, network type, SIM; also the heartbeat (every 60 s) |
| `POST /v1/phone/received` | phone → server | Batch of received SMS `{id, sender, body, received_at, sim}`; server answers with the ids it stored. The phone deletes only confirmed ids from its queue (at-least-once; the server ignores repeated ids). |
| `GET /v1/phone/outbox?wait=55` | phone → server | Long-poll: returns replies to send `{id, to, text}` as soon as there are any, or `[]` after 55 s |
| `POST /v1/phone/sent` | phone → server | Per reply: `sent` / `delivered` / `failed` + error, from Android's send and delivery reports |

Phone liveness on the server = time since the last `hello` or `outbox` request; the existing ntfy watchdog uses that
instead of inbox polling.

### Pairing

`offping pair` on the server creates the device token and the self-signed certificate (both stored 0600 next to
`.env`) and prints one pairing line, `offping://<host>:<port>[,<host>:<port>…]#<token>.<fingerprint>`, also as a QR
code if it can. The app scans or pastes it once. Re-running `pair` revokes the old token; a running server picks up
the new one by itself (restart only after `--new-cert` or a `PHONE_LISTEN` change). Up to four addresses share the
token and certificate; the app prefers them in the order given.

## App behaviour

- **SMS in:** a manifest `SMS_RECEIVED` receiver (Android delivers this even when the app is not running) writes the
  message to a small local queue (SQLite via Room or plain SQLite) and wakes the sender worker.
- **Connection:** a foreground service (one quiet notification: "OffPing: connected / waiting for server") runs the
  long-poll loop with exponential backoff (5 s → 5 min) when the server is unreachable, so a sleeping server is fine.
- **SMS out:** `SmsManager.divideMessage` + `sendMultipartTextMessage` on the chosen SIM, with sent and delivery
  `PendingIntent`s reported back. A per-day cap (default 150, like today's gateway setting) protects the plan.
- **Owner commands by SMS** (only from the owner's numbers, case and spaces ignored):
  - `STATUS` → "OffPing: server contact 12 s ago via 192.168.1.50:8443 | queue 0 | battery 71% charging | Wi-Fi |
    app 0.3.0", plus the latest error in plain words while nothing has worked since.
  - `FIX` → reconnect now, ask Tailscale to connect (its public intent), reply with the result.
  These never go to the AI, so a reply comes even when the server is down.
- **Several addresses:** the app uses the first address that works (home: 4 s connect timeout). A connection
  failure moves on to the next address at once; while on a later one it tries the first again every 5 min.
- **Errors on screen:** the last failed request in plain words ("nothing answers at … (is offping running?)",
  "the server refused this pairing (HTTP 401): pair again…"), with its age. No outside error service.
- **Alerts:** if the server is unreachable for more than 15 min, the app texts the owner once, and once more when it
  is back (replacing MacroDroid's VPN alert). Low battery (< 20 %, not charging) also texts the owner once.
- **Boot:** `RECEIVE_BOOT_COMPLETED` starts the service. The app asks for the battery-optimisation exemption once and
  shows the ColorOS steps (Auto launch, lock in Recents).

## Android limits to design around

| Limit | Handling |
|---|---|
| Sideloaded apps can't get SMS permissions at first (Android 13+ "restricted settings") | One-time step: App info → ⋮ → **Allow restricted settings**, then grant SMS. Shown in the app's setup screen. |
| Foreground service types (Android 14+); `dataSync` is time-limited on Android 15 | Use type `specialUse` with a stated reason (allowed for sideloaded apps; Play rules don't apply) |
| ColorOS kills background apps | Foreground service + battery exemption + Auto launch + Recents lock; the SMS receiver still fires and queues even if the service was killed |
| Doze delays network while the screen is off | Received SMS wake the app (high-priority broadcast); the long-poll is held by the foreground service; heartbeat gaps are tolerated |
| Non-default SMS app | Fine: receiving the broadcast and sending need no default-SMS role; the phone's own Messages app keeps working |

## Build and install (all free)

- Kotlin + AndroidX only (no third-party libraries; HTTPS via the platform with a pinned trust manager). Target SDK
  35/36, minimum SDK 29 (Android 10).
- On the Mac: Android SDK is already installed (`/opt/homebrew/share/android-commandlinetools`, platforms 34-36);
  add a JDK (`brew install openjdk@17`); the Gradle wrapper downloads Gradle itself.
- Signed with our own release key (kept out of git), installed with `adb install` (USB debugging on only while
  installing). Source in `android/` in this repo; licence as the rest of OffPing.

## Milestones

1. ✅ **Server side in Go** (done 2026-12-13, `go/internal/bridge/companion.go`, `pairing.go`, `link.go`; tested with
   a fake phone client that pins the certificate, under the race detector; not used live yet): `Gateway` interface, `GATEWAY_MODE=companion`, the four endpoints, TLS
   + pinning + tokens, `offping pair`; tests with a fake phone client, then the existing end-to-end suite.
2. ✅ **App MVP** (done 2026-12-13; 5 unit tests, a live test of the app's network code against the real Go server with
   the local AI answering, Android lint clean apart from deliberate warnings): pairing, SMS in → queue → push, outbox long-poll → send → reports, foreground service, boot start.
3. ✅ **Trial on the gateway phone** (started 2026-12-13, over home Wi-Fi, no Tailscale; real AI, MORE and STATUS passed) next to SMS Gateway: the server uses one mode at a time; switch with `GATEWAY_MODE` and
   roll back the same way. Real SMS tests as for the Go trial.
4. **Owner commands and alerts** in the app; then uninstall MacroDroid.
5. After a stable period: make companion the default in `offping setup`, keep SMS Gateway as a documented alternative.
6. Later, separate: an on-phone model so `AI` answers work with no server at all.

## As built (milestone 1)

- `GATEWAY_MODE=companion` + `PHONE_LISTEN=host:port` (a host is required, so it never listens on every address by
  accident). `offping pair [--address host:port] [--new-cert]` writes `phone-cert.pem`, `phone-key.pem` and
  `phone-pairing.json` (all 0600; only the token's SHA-256 is stored) and prints the pairing line once.
- `hello` answers `{"protocol": 1, "outbox": <queued replies>}`. `received` answers `{"stored": [ids]}`, including
  repeats, so the phone can drop them; repeats are not answered twice (last 500 ids remembered).
- `outbox` waits at most 60 s (`?wait=`), and offers a reply again if the phone hasn't reported on it within 2 min, so
  the app must ignore an id it already sent. `sent` takes `sent`, `failed` (with `error`) and `delivered`.
- Received texts and queued replies live in `companion.json` (0600) until handled or reported, so a server restart
  loses nothing. A reply the phone hasn't sent within 90 s stays queued; the bridge logs a send error meanwhile.
- No request for 150 s = phone unreachable: the ntfy watchdog alerts as before; `offping check` / `status` show the
  last contact, app version, battery and network.
- Known limit: with the server's deep sleep on, the phone can't reach a sleeping server, and the app's back-off must
  stay short (≤ 30 s) to catch the server's wake window. The server currently stays awake, so this doesn't apply yet.

## Defaults chosen for the MVP (owner can change them)

- Pairing by **pasting the line** (no camera permission, no QR library). A QR code can come later.
- **No message history** in the app: only the unsent queue and the ids of sent replies (kept two days).
- App name **"OffPing Gateway"**; package `io.github.vjkumar7797.offping`; Android 10+ (minSdk 29), target 35.
- Debug-signed APK for the trial; a release signing key (kept out of git) before wider use.

## Next stages (fewer moving parts)

1. **Home Wi-Fi without Tailscale (default for a phone that stays at home).** The sender can text from anywhere; only
   the gateway phone and the server must reach each other. With the pinned TLS, the app can use the server's LAN
   address directly; Tailscale is then only needed if the gateway phone leaves home. No extra code, a setup choice.
2. **Everything on the gateway phone (hybrid).** A small model inside the app answers `AI` when the server is
   unreachable (or, for the simplest kit, always): one old phone + SIM, no computer, no Tailscale, no Wi-Fi. `AIPRO`
   still needs the server (or a paid API). Trade-offs: smaller and slower models than the server's, the phone should
   stay on charge, and the inference engine (e.g. llama.cpp, MIT) becomes the app's one large dependency.
