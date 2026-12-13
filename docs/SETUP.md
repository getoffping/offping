# Setup

## 1. Gateway phone

Tested on an Oppo Reno-series phone running SMS Gateway for Android v1.79.2.

1. Download `app-release.apk` from the [official releases](https://github.com/capcom6/android-sms-gateway/releases).
2. Install it on the phone. Over USB with adb:
   ```bash
   adb install -r app-release.apk
   ```
   On Oppo/OnePlus, first turn on **Developer options → Install via USB** (otherwise `INSTALL_FAILED_VERIFICATION_FAILURE`).
3. Open the app, allow the SMS / phone / notification permissions.
4. Set the app's battery usage to **Unrestricted**.
5. Turn on **Local server**, tap **Start Service**, and turn on **Start on boot**.
6. Note the local address (`192.168.x.x:8080`), username and password shown on the home screen.

Check it from the server:
```bash
curl -u sms:PASSWORD http://PHONE_IP:8080/health
```

> On macOS with Homebrew's `android-commandlinetools`, adb is at
> `/opt/homebrew/share/android-commandlinetools/platform-tools/adb` (not on PATH).

## 2. Server: Omarchy / Arch Linux (current)

```bash
git clone https://github.com/getoffping/offping ~/offping && cd ~/offping
cp .env.example .env && chmod 600 .env   # fill it in
bash setup_omarchy.sh
```

The script installs `python`, `ollama` and `tailscale` with pacman, downloads the model, and installs
`offping` as a systemd **user** service with lingering enabled, so it runs at boot without a login.

```bash
systemctl --user restart offping
journalctl --user -u offping -f
```

Subscription backends (optional, need internet):
```bash
claude        # then /login, /exit. The Claude *desktop app* sign-in doesn't count.
claude auth status   # must show "loggedIn": true
codex login   # choose "Sign in with ChatGPT"
```

### Remote access over SSH

SSH runs on a non-standard port, allowed only from the home LAN:
```bash
echo 'Port 2222' | sudo tee /etc/ssh/sshd_config.d/10-port.conf
sudo sshd -t && sudo systemctl restart sshd
sudo ufw allow from 192.168.1.0/24 to any port 2222 proto tcp
```
Log in with an SSH key; the admin Mac's public key is in `~/.ssh/authorized_keys`.

## 3. Server: macOS (prototype)

```bash
brew install ollama   # or the Ollama app
. ./.env && nohup python3 -u bridge.py > bridge.log 2>&1 &
```

## 4. Different networks: Tailscale

Needed when the gateway phone isn't on the server's Wi-Fi.

1. On the server: `sudo tailscale up --operator=$USER --accept-dns=false` and open the printed link to sign in.
   (`--accept-dns=false` leaves normal DNS alone; undo anything with `sudo tailscale down`.)
2. On the gateway phone: install the Tailscale app, tap **Log in**, allow the VPN prompt.
   To keep your email off the phone, open the `https://login.tailscale.com/a/…` link it shows on another device
   where you're signed in (over USB: `adb logcat -d | grep login.tailscale.com/a/`) and click **Connect**.
   Don't choose an exit node. If you turn on Always-on VPN, leave "Block connections without VPN" **off**.
3. Put the phone's Tailscale address in `.env`: `GATEWAY_URL=http://100.x.y.z:8080`.
4. `systemctl --user restart offping`
5. On the phone, keep **mobile data on** and set both **SMS Gateway** and **Tailscale** to battery usage
   **Unrestricted**. Then the phone keeps working when it leaves Wi-Fi (tested). Polling every 5 s uses roughly
   10–30 MB/day of data; raise `POLL_SECONDS` to use less.

## Configuration (`.env`)

| Variable | Default | Meaning |
|---|---|---|
| `GATEWAY_URL` | required | Gateway phone, `http://IP:8080` |
| `GATEWAY_FALLBACK_URL` | off | Second address for the same phone (its home Wi-Fi IP). Used only when `GATEWAY_URL` is unreachable; the primary is retried every 60 s. Reserve the phone's IP in your router. |
| `GATEWAY_USER` / `GATEWAY_PASS` | `sms` / — | From the app's home screen |
| `ALLOWED_NUMBERS` | required | Comma-separated, with country code (`+91…`) |
| `OLLAMA_MODEL` | `qwen3:4b-instruct` | Any Ollama model; instruct (non-reasoning) models answer fastest |
| `OLLAMA_KEEP_ALIVE` | `24h` | How long the model stays loaded |
| `AIPRO_MODEL` | `claude-haiku-5-5` | Model for `AIPRO` |
| `AIPRO_EFFORT` | `medium` | `low`, `medium`, `high`, `xhigh`, `max` |
| `CODEX_MODEL` | CLI default | Optional model for `GPT` |
| `CONTEXT_TURNS` | `6` | Exchanges remembered per conversation |
| `CONTEXT_IDLE_MINUTES` | `30` | Silence before a conversation resets |
| `STATE_FILE` | `conversations.json` | Where conversations are stored |
| `MARK_DIR` | bridge folder | Where the bridge writes signal files for the sleeper |
| `SMS_PIN` | off | If set, texts must be `<TRIGGER> <PIN> <question>` |
| `RATE_PER_HOUR` | `20` | Answers per sender per hour |
| `RATE_PER_DAY` | `100` | Answers per day in total |
| `MAX_REPLY_CHARS` | `300` | Characters per SMS reply (2 GSM-7 parts) |
| `ANSWER_MAX_CHARS` | `900` | Whole answer; split into numbered replies, the rest sent on `MORE` |
| `CACHE_FILE` | `answer_cache.json` | Past answers for the offline fallback |
| `CACHE_SIZE` | `500` | Answers kept |
| `CACHE_MIN_SIMILARITY` | `0.5` | How close a question must be to reuse a cached answer |
| `POLL_SECONDS` | `5` | Inbox check interval |

## Hardening

See [SECURITY.md](SECURITY.md). Run `bash harden_lenovo.sh` on the server after `setup_omarchy.sh`.

## Always on

- **Chosen: sleep when quiet.** `bash install_sleeper.sh` (`--undo` removes it). Deep-sleeps after 5 min with no
  answered text and wakes on the clock every 2 min to check the inbox. Worst-case first reply about 2½ min; then
  about 10 s while a conversation is going. Stays awake while answering, while an SSH session is open, or while
  `~/offping/.stay_awake` exists. Tested: woke itself after 62 s; Wi-Fi back in 8 s, phone/gateway/Ollama/bridge in 11 s.
- **Alternative: never sleep.** `bash keep_awake_lenovo.sh` (lid ignored, suspend masked; `--undo` reverts).
  Don't use it together with the sleeper (the installer undoes it).
- **What already comes up at boot without a login:** Wi-Fi (the home Wi-Fi is saved system-wide), `tailscaled`,
  `ollama`, and the bridge (systemd user service with linger).
- **Power-on after an outage:** needs the BIOS. On IdeaPads, enter it with the Novo pinhole button
  (laptop off) → **BIOS Setup** → Configuration, and look for an option to power on when AC is connected.
- **Blocker: disk encryption.** After any reboot, LUKS waits for the passphrase at the keyboard, so nothing starts until
  someone types it. See DECISIONS.md (unattended boot).
