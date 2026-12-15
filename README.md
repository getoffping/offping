# OffPing

**AI by SMS. No internet needed on your phone.**

🌐 **Website:** [getoffping.github.io](https://getoffping.github.io/) · 📖 **The build story:** [blog/offping.md](blog/offping.md)

Text an AI from any phone using plain SMS: no mobile data, no Wi-Fi, no app on your phone. OffPing is a free,
self-hosted **SMS AI chatbot**: a spare Android phone with a SIM is the gateway, and your own computer answers with a
local **Ollama** model (works offline) or your existing **Claude** / **ChatGPT** plan.

Your phone needs only signal. The spare phone and the computer reach each other over your home Wi-Fi (no internet
needed for that), or over Tailscale if the spare phone travels. `AIPRO` and `GPT` also need internet on the computer.

```
Your phone ──SMS──▶ Spare phone: OffPing Gateway app ──home Wi-Fi (pinned HTTPS)──▶ Computer: offping
 (data off)          queues texts, answers STATUS/FIX       or Tailscale                Ollama / Claude / Codex
```

| Text | Answer |
|---|---|
| `AI <question>` | Local Ollama model (no internet needed) |
| `AIPRO <question>` | Your Claude plan via Claude Code |
| `GPT <question>` | Your ChatGPT plan via Codex (**experimental**) |
| `MORE` | The next part of a long answer |
| `#12` / `#12 MORE` (or `MORE #12`) / `#12 <follow-up>` | Replay answer #12, its next part, or ask about it again |
| `AIPRO #12 is this correct?` | Ask Claude to check answer #12 |
| `<TRIGGER> new` | Start a fresh conversation |
| `STATUS` / `FIX` | Answered by the spare phone itself, even when the computer is off |

Only numbers you allow get answers; an optional PIN guards against faked senders (`AI 4821 why…`). Replies use the
GSM-7 SMS alphabet in parts of up to 300 characters, follow-ups are remembered, and every answer ends with a tag.
The spare phone texts you if the computer has been unreachable for 15 minutes, and at low battery.

## Quick start

Full guide: **[docs/GETTING_STARTED.md](docs/GETTING_STARTED.md)** (about 20 minutes).

1. **Computer:** download `offping` for your system from [Releases](https://github.com/getoffping/offping/releases)
   (Linux PC, Raspberry Pi, macOS), optionally install [Ollama](https://ollama.com), then run `./offping setup`.
   It tests each step, starts OffPing in the background and shows a pairing QR code.
2. **Spare phone:** install `offping-gateway-<version>.apk` from the same release, allow SMS, scan the QR code, enter
   your number, allow running in the background.
3. From your own phone, text `AI ping` to the spare phone's number.

Check on it any time: `offping status`, `offping logs -f`, `offping check`.
Build from source: `cd go && go build ./cmd/offping` (Go 1.26+), and the app with `cd android && ./gradlew assembleRelease`.

## Docs

- [docs/GETTING_STARTED.md](docs/GETTING_STARTED.md): set it up
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): how the pieces fit and why
- [docs/COMPANION_APP.md](docs/COMPANION_APP.md): the Android app's design and protocol
- [docs/SECURITY.md](docs/SECURITY.md): threats, controls, and `offping harden`
- [docs/DECISIONS.md](docs/DECISIONS.md), [docs/CHANGELOG.md](docs/CHANGELOG.md), [blog/offping.md](blog/offping.md)

## Requirements

- A spare Android phone (Android 10+) with an active SIM that includes SMS
- A computer that stays on: Linux (PC or Raspberry Pi) or macOS
- Optional: [Ollama](https://ollama.com) for the free local AI; Claude Code / Codex signed in to your own plans
- Optional: [Tailscale](https://tailscale.com) (free plan) if the spare phone leaves your home Wi-Fi

## License

**Source-available, free for non-commercial use**, under the
[PolyForm Noncommercial License 1.0.0](LICENSE). You may use, study, modify and share this project for any
non-commercial purpose (personal use, research, education, hobby projects, charities). **Commercial use is
not permitted** without separate permission from the author. This isn't an OSI "open source" license,
because it restricts commercial use.

Third-party software keeps its own license: the Go libraries `golang.org/x/text` and `rsc.io/qr` (BSD-3), and
software used but not included here, such as Ollama, Tailscale, Claude Code, Codex and (for the older gateway mode)
[SMS Gateway for Android](https://github.com/capcom6/android-sms-gateway) (Apache-2.0).

## Disclaimer

Provided as-is, with no warranty. You're responsible for your SMS costs, your subscriptions' terms of use, and
what you ask the models. Small local models make things up, including phone numbers and facts. Don't rely on
them for medical, legal or financial decisions.
