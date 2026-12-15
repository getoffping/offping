# Getting started with OffPing

Text an AI from any phone, with mobile data and Wi-Fi off. You need:

- **A spare Android phone** (Android 10 or newer) with a SIM that can send SMS. It stays at home on your Wi-Fi.
- **A computer that stays on**: an old laptop, a Raspberry Pi 4/5 or a Mac.
- **Your own phone**: any phone that can send SMS. Nothing is installed on it.

About 20 minutes. Everything is free; you only use the SMS in your plan.

## 1. The computer

1. Download `offping` for your computer from the releases page (`offping-<version>-linux-amd64` for most PCs,
   `-linux-arm64` for a Raspberry Pi, `-darwin-arm64` for an Apple-silicon Mac) and check it against `SHA256SUMS`.
2. Optional but recommended: install [Ollama](https://ollama.com/download) for the free local AI (`AI` texts).
   For `AIPRO`, install Claude Code and sign in with your own Claude plan.
3. Run the setup and answer its questions:

   ```bash
   chmod +x offping-*-linux-amd64 && ./offping-*-linux-amd64 setup
   ```

   Choose **1) OffPing Gateway app**. Setup suggests this computer's home-network address (plus its Tailscale address,
   if it has one, for when the phone is away), offers to download the
   AI model, writes your settings (readable only by you), starts OffPing in the background, and at the end shows a
   **pairing QR code**. Leave it on screen.

   On Linux, if setup prints a `sudo ufw allow …` line, run it once so the phone can reach the computer, and
   `sudo loginctl enable-linger $USER` so OffPing keeps running after you log out.

## 2. The spare phone

1. Copy `offping-gateway-<version>.apk` to the phone (USB, or download it on the phone) and open it. Android asks
   to allow installing from this source; allow it once.
2. Open **OffPing Gateway**:
   - **Allow SMS and notifications.** If Android says the setting is restricted: App info → ⋮ → *Allow restricted
     settings*, then try again.
   - **Pair:** point the phone's camera at the QR code on the computer, copy the text it shows, paste it in the
     app, tap **Pair and start**.
   - **Your number(s):** the phone(s) allowed to use OffPing, with country code (e.g. `+919876543210`).
   - **Allow running in the background.**
3. Keep it running (important on Oppo, Realme, OnePlus, Xiaomi, Vivo): turn on *Auto launch* for the app, allow
   background activity in its battery settings, and lock it in Recents. Keep Wi-Fi on during sleep.

## 3. Try it

From your own phone, text the spare phone's number:

| Text | Answer |
|---|---|
| `AI why is the sky blue?` | from the local AI on your computer |
| `AIPRO …` | from your Claude plan (if set up) |
| `MORE` | the next part of a long answer (`MORE #12` or `#12 MORE` for answer #12) |
| `#12 …` | a follow-up to answer #12 (every answer ends with its tag) |
| `AI new` | start a fresh conversation |
| `STATUS` / `FIX` | answered by the spare phone itself, even when the computer is off |

The spare phone texts you if the computer has been unreachable for 15 minutes, and when its battery runs low.

## Check on it

```bash
offping status      # running? last inbox check? any outage?
offping logs -f     # live log
offping check       # settings, AI model, Claude sign-in, the phone's last contact
```

## Away from home

If the spare phone leaves your home Wi-Fi, install Tailscale on both the phone and the computer and give the
server both addresses, home first: `PHONE_LISTEN=<home address>:8443,<100.x.y.z address>:8443` in `.env`
(`offping setup` suggests this). Restart OffPing, run `offping pair`, and pair the app again. The app then uses
home Wi-Fi when it can and Tailscale when it's away, and switches by itself. Open port 8443 on both in the firewall:
`sudo ufw allow from <home network>/24 to any port 8443 proto tcp` and
`sudo ufw allow in on tailscale0 to any port 8443 proto tcp` (`sudo offping harden` does both).
