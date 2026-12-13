---
title: "OffPing: I can text an AI with my mobile data off, for ₹0"
description: "How I built OffPing, an SMS-to-AI bridge, from a spare Android phone, an old laptop and free software: local models when the internet is down, my existing Claude and ChatGPT plans when it isn't."
tags: [sms, llm, ollama, tailscale, selfhosted, android]
date: 2026-11-30
---

*AI by SMS. No internet needed on your phone.*

I wanted to ask an AI a question from my phone, with **mobile data and Wi-Fi switched off**, using the plain
Messages app every phone already has. No app to install, no data pack, no new monthly bill.

It works now. I text `AI why is the sky blue?` and a few seconds later an SMS comes back with the answer. If I
want a stronger model, I text `AIPRO …` and my existing Claude subscription answers instead.

I call it **OffPing**. This post covers how it works, the dead ends I hit on the way, and what it cost: nothing beyond the SMS
already in my plans.

## The constraint: zero budget

The rules I set myself:

- **No new spending.** No paid SMS service, no API credits, no new SIM.
- **Plain SMS on the asking side.** It has to work from any phone, with data off.
- **Use what I already have:** an old laptop, a spare Android phone with an active SIM, and the AI subscriptions I already pay for.

## Dead ends first

**My ISP's phone number.** My fiber broadband came with a landline number. I hoped a script could send and receive texts
through it. It's a voice-only VoIP line. Most bundled fiber landlines are.

**Cloud SMS providers.** The usual answer is Twilio or similar. On the India route, recipients can't reply to the number,
which kills a two-way chat. I couldn't find a free provider offering a dedicated two-way Indian number with API access.

**Hosted Android gateways.** Some services turn your Android phone into a gateway, but route everything through
their cloud. That means a signup, a third party seeing your messages, and internet on the gateway phone.

The useful realisation: **the SMS number has to come from a real SIM.** Software can't create a number that ordinary
phones can text. So the spare Android phone with its existing SIM *is* the SMS service.

## The setup

```
My phone ──SMS──▶ Gateway phone (Android + SIM) ◀── Tailscale ──▶ Old laptop at home
(data off)        SMS Gateway for Android                          bridge.py + Ollama
                  (local REST API)                                 + Claude Code / Codex CLIs
```

- **Gateway phone:** an Android phone running [SMS Gateway for Android](https://github.com/capcom6/android-sms-gateway),
  an open-source app with a *local server* mode. It exposes a small REST API on the phone itself: read the inbox,
  send an SMS. No cloud involved.
- **Server:** an old Lenovo IdeaPad (4 threads, 8 GB RAM, no usable GPU) running Omarchy, an Arch-based Linux.
  It runs [Ollama](https://ollama.com) with `qwen3:4b-instruct`, plus a ~300-line Python script with no dependencies.
- **Link:** [Tailscale](https://tailscale.com) (free plan) gives the laptop and the gateway phone stable private
  addresses. The phone can be on home Wi-Fi or mobile data anywhere, and the laptop still reaches it.

## How a text becomes an answer

1. I text `AI <question>` to the gateway phone's number.
2. The bridge on the laptop checks the phone's inbox every 5 seconds.
3. If the sender is on the allowlist and the text starts with a trigger word, the matching model answers.
4. The answer is cleaned and trimmed, and sent back through the phone's API as an SMS.

Three trigger words pick the model:

| Text | Model | Needs internet at the server? |
|---|---|---|
| `AI …` | Local `qwen3:4b-instruct` via Ollama | **No.** Works with the home internet down. |
| `AIPRO …` | Claude Haiku via my Claude subscription (Claude Code CLI) | Yes |
| `GPT …` | My ChatGPT plan (Codex CLI), experimental | Yes |

The subscription backends don't use API keys. They run the official command-line tools in non-interactive mode,
with all tools disabled (Claude) or a read-only sandbox (Codex). That means **no extra cost** beyond plans I
already pay for.

### Details that made a big difference

- **Polling instead of webhooks.** The gateway app can push incoming texts to a webhook, but only to HTTPS URLs
  (or localhost). My first prototype tunnelled a localhost webhook over USB with `adb reverse`. It worked, but tied
  the phone to a cable. Polling the phone's inbox over plain HTTP removed the cable and the HTTPS requirement in
  one go. Over Tailscale that HTTP traffic is encrypted anyway.
- **Pick the right model tag.** The default `qwen3:4b` tag turned out to be a reasoning-only build. It ignored the
  "don't think" flag, put its inner monologue ("Hmm, the user is asking…") into my SMS, and took up to 98 seconds.
  `qwen3:4b-instruct` answers directly in about **8 seconds** on this CPU.
- **Keep the model loaded.** Loading the model from disk costs ~30 seconds, so the bridge asks Ollama to keep it in RAM.
- **GSM-7 or pay double.** One emoji or curly quote switches an SMS from the GSM-7 alphabet (160 characters, or
  153 per part when split) to UCS-2 (70, or 67 per part). A 300-character reply with a 😏 went out as roughly 5 SMS instead of 2. Every reply is
  now mapped to GSM-7 before sending: straight quotes, plain dashes, no emoji.
- **Conversations.** Each sender keeps a short memory per trigger word: the last 6 exchanges, reset after 30 minutes
  of silence or on `AI new`. So follow-ups like "and why is it red at sunset?" work.

## Where internet is still needed

"No data" describes my side: the phone I text from needs only signal. The two devices doing the work need a
network link to each other:

- **Both at home:** the gateway phone and the laptop just share the home Wi-Fi router. The router doesn't need a working
  internet connection, and `AI` uses the local model, so this setup needs no internet service at all.
- **Gateway phone away from home:** it needs mobile data or some Wi-Fi with internet, so Tailscale can link it back to the laptop.
- **`AIPRO` and `GPT`:** the laptop needs internet, because those run on my online Claude and ChatGPT plans.

## Making it work from anywhere

The gateway phone doesn't need to be at home. With Tailscale on both the laptop and the phone, I tested the phone on
**mobile data only, Wi-Fi off**. Tailscale reconnected by itself, kept the same address, and made a direct
connection at about 50 ms. A real text was answered and delivered normally.

So three places work: my phone anywhere with signal, the gateway phone anywhere with signal and some internet,
and the laptop at home.

To keep my email off the gateway phone, I didn't sign in to Tailscale on it. I started the login on the phone and
approved its one-time login link from a computer where I was already signed in.

## Saving power: sleep when quiet

A laptop idling 24/7 draws power for no reason, so the server now **sleeps when nobody is texting**:

- After 5 minutes with no answered texts, it goes into deep sleep (S3).
- The laptop's real-time clock wakes it every 2 minutes (`rtcwake`). It reconnects, checks the inbox, answers
  anything waiting, and goes back to sleep if there's nothing.
- Texts sent while it sleeps wait safely in the phone's inbox.

I tested one sleep cycle before building it: it woke itself after 62 seconds, Wi-Fi was back in 8 seconds, and
everything else in 11. In a real test, a text that arrived during sleep was answered and delivered **36 seconds**
later. The worst case is about 2½ minutes for the first reply after a quiet spell. After that, it stays awake
and replies take about 10 seconds.

Wake-on-LAN wasn't an option: it needs wired Ethernet and the same local network. The laptop uses a USB Wi-Fi
stick, and the gateway phone is often on mobile data.

## Locking it down

A phone that sends SMS on command, plus a laptop with my AI subscriptions signed in, is worth protecting:

- **Allowlist:** only my number gets answers, and the bridge refuses to start without one.
- **Optional SMS PIN:** sender numbers can be spoofed, so a PIN after the trigger word (`AI 4821 …`) proves it's me.
- **Rate limits:** 20 answers per hour per sender and 100 per day in the bridge, plus a 150 SMS/day cap inside the gateway app.
- **Tailscale policy:** only the laptop may reach the phone, and only on the gateway port. The laptop accepts no
  incoming Tailscale connections (`shields-up`).
- **The laptop:** key-only SSH on a non-standard port, LAN-only firewall rules, full-disk encryption, no auto-login,
  short log retention. The root-run sleep service runs from a root-owned copy, never from a user-writable folder.
- **The models:** Claude runs with no tools and Codex read-only, so a cleverly worded text can't make them change anything.

## What didn't work: pictures

I wanted to text a photo and ask about it. Photos need **MMS**, not SMS. The gateway app can receive MMS, and Claude
can read images, so the code side would be small. But my mobile plan doesn't include MMS, and adding it would
break the zero-budget rule. Shelved for now.

## The numbers

| Measure | Result |
|---|---|
| Local model reply, warm | ~8 s |
| Claude (Haiku) reply | ~6 s |
| SMS delivery after sending | ~2–3 s |
| First reply after a quiet spell (laptop asleep) | up to ~2½ min |
| Extra spending | ₹0 (SMS on existing plans) |

## Has anyone done this before?

The core idea, texting an AI over SMS, isn't new. Others have built SMS-to-AI gateways for offline use, and there
are projects connecting Android SMS gateways to local Ollama models (see
["When the Internet Goes Dark"](https://lhemamou.github.io/miscellaneous/sms-llm-gateway) and the
[TextBee](https://github.com/vernu/textbee) ecosystem). What I didn't find was this particular combination:

- **one number, three models** by trigger word: local, Claude subscription and ChatGPT subscription;
- **subscriptions through the official CLIs** instead of API keys;
- **a gateway phone that works anywhere**, over Tailscale, with no public server;
- **hardening and a server that sleeps** on a timer, all at zero extra cost.

## Try it

The code, setup guide, security checklist and design decisions are on GitHub:
**[OffPing on GitHub](https://github.com/getoffping/offping)**.

It's **free for non-commercial use** under the PolyForm Noncommercial License 1.0.0: use it, learn from it, adapt it
for yourself, but not for commercial purposes.

You'll need an Android phone with an active SIM, a computer that can stay on, and about an hour.

*Built with help from Claude Code.*
