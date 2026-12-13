# OffPing

**AI by SMS. No internet needed on your phone.**

🌐 **Website:** [getoffping.github.io](https://getoffping.github.io/) · 📖 **The build story:** [blog/offping.md](blog/offping.md)

Text an AI from any phone using plain SMS: no mobile data, no Wi-Fi, no app. OffPing is a free, self-hosted
**SMS AI chatbot**: a spare Android phone acts as the SMS gateway, and your own computer answers with a local
**Ollama** model (works offline) or your existing **Claude** / **ChatGPT** plan.

Your phone needs only signal. The spare phone and the server need a network link to each other: the same home
Wi-Fi router is enough (no internet service required) when both are at home; away from home, the spare phone needs
mobile data or Wi-Fi with internet. `AIPRO` and `GPT` also need internet on the server.

Zero budget: built from free software, an old laptop and a spare Android phone with an existing SIM.
The only running cost is SMS on the plans you already have.

```
Your phone ──SMS──▶ Gateway phone (Android + SIM) ◀──Wi-Fi / Tailscale──▶ Server (laptop)
 (data off)          SMS Gateway for Android            polls inbox,        Ollama / Claude / Codex
                     Local Server mode                  sends replies
```

| Text starts with | Answered by | Server needs internet? |
|---|---|---|
| `AI <question>` | Local Ollama model | No |
| `AIPRO <question>` | Claude subscription via `claude` CLI: Haiku 5.5, medium effort | Yes |
| `GPT <question>` | ChatGPT plan via `codex` CLI (**experimental**, not yet tested end to end) | Yes |
| `<TRIGGER> new` | Forget that conversation, start fresh | No |
| `MORE` | Next part of a long answer | No |

With `SMS_PIN` set, put the PIN right after the trigger: `AI 4821 why is the sky blue?`

Follow-up questions work: each number keeps a short conversation per trigger (last 6 exchanges, reset after 30 min idle).
Replies are plain text in the GSM-7 SMS alphabet (no emoji or curly quotes), trimmed to 300 characters, so 2 SMS. Only numbers in `ALLOWED_NUMBERS` get answers.

## Quick start

1. **Gateway phone:** install [SMS Gateway for Android](https://github.com/capcom6/android-sms-gateway/releases), enable **Local Server**, tap **Start Service**. See [docs/SETUP.md](docs/SETUP.md#1-gateway-phone).
2. **Server:** copy `.env.example` to `.env`, fill it in, then:
   - Omarchy/Arch: `bash setup_omarchy.sh` (installs Ollama + Tailscale, runs the bridge as a service)
   - Anywhere else: `. ./.env && python3 bridge.py`
3. Text `AI ping` to the gateway phone's number.

Test without a phone: `python3 test_mock.py` (fake gateway + real Ollama).

## Docs

- [docs/SETUP.md](docs/SETUP.md): full setup for the phone, macOS and Omarchy
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): how the pieces fit and why
- [docs/DECISIONS.md](docs/DECISIONS.md): options considered and what was chosen
- [docs/SECURITY.md](docs/SECURITY.md): threats, controls and the owner's checklist
- [docs/CHANGELOG.md](docs/CHANGELOG.md): what changed, when
- [blog/offping.md](blog/offping.md): the story of building it

## Requirements

- An Android phone with an active SIM that includes SMS (the gateway)
- A computer that stays on: Linux (tested on Omarchy/Arch) or macOS, Python 3, [Ollama](https://ollama.com)
- Optional: [Tailscale](https://tailscale.com) (free plan) if the gateway phone isn't on the server's network
- Optional: Claude Code and/or Codex CLI signed in to your own subscriptions for `AIPRO` / `GPT`

## License

**Source-available, free for non-commercial use**, under the
[PolyForm Noncommercial License 1.0.0](LICENSE). You may use, study, modify and share this project for any
non-commercial purpose (personal use, research, education, hobby projects, charities). **Commercial use is
not permitted** without separate permission from the author. This isn't an OSI "open source" license,
because it restricts commercial use.

Third-party software used but not included here keeps its own license, for example
[SMS Gateway for Android](https://github.com/capcom6/android-sms-gateway) (Apache-2.0), Ollama, Tailscale,
Claude Code and Codex.

## Disclaimer

Provided as-is, with no warranty. You're responsible for your SMS costs, your subscriptions' terms of use, and
what you ask the models. Small local models make things up, including phone numbers and facts. Don't rely on
them for medical, legal or financial decisions.
