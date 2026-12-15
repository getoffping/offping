// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	moreWords  = map[string]bool{"more": true, "next": true, "continue": true}
	resetWords = map[string]bool{"new": true, "reset": true, "clear": true}
)

// Bridge is one running SMS bridge.
type Bridge struct {
	cfg      *Config
	gateway  *Gateway // SMS Gateway for Android's API (also used by check)
	link     Link
	backends map[string]Backend
	state    *State
	limiter  *RateLimiter
	watchdog *Watchdog
	log      *log.Logger
	now      func() float64 // seconds since the epoch, like Python's time.time()
}

// New builds a bridge from its configuration. logger may be nil (standard output).
func New(cfg *Config, logger *log.Logger) *Bridge {
	if logger == nil {
		logger = log.New(os.Stdout, "", 0)
	}
	b := &Bridge{cfg: cfg, gateway: NewGateway(cfg, logger), state: LoadState(cfg.StateFile),
		limiter: NewRateLimiter(cfg.RatePerHour, cfg.RatePerDay), log: logger, now: epochNow}
	b.backends = b.defaultBackends()
	if cfg.Companion() {
		b.link = newCompanionLink(cfg, logger)
	} else {
		b.link = newSMSGatewayLink(b.gateway)
	}
	return b
}

func epochNow() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// Route returns (trigger, question) for "<TRIGGER> [PIN] <question>", else ("", "").
// With a PIN configured, the word after the trigger must match it exactly; otherwise the
// text is ignored without any reply.
func Route(text, pin string) (string, string) {
	word, rest, _ := strings.Cut(strings.TrimSpace(text), " ")
	trigger := strings.TrimRight(strings.ToLower(word), ":,")
	if !isTrigger(trigger) {
		return "", ""
	}
	if pin != "" {
		var given string
		given, rest, _ = strings.Cut(strings.TrimSpace(rest), " ")
		if subtle.ConstantTimeCompare([]byte(given), []byte(pin)) != 1 {
			return "", ""
		}
	}
	question := strings.TrimSpace(rest)
	if question == "" {
		return "", ""
	}
	return trigger, question
}

func isTrigger(word string) bool {
	for _, t := range Triggers {
		if t == word {
			return true
		}
	}
	return false
}

// RateLimiter caps answered texts per sender per hour and in total per day.
type RateLimiter struct {
	perHour, perDay int
	hits            map[string][]float64
}

func NewRateLimiter(perHour, perDay int) *RateLimiter {
	return &RateLimiter{perHour: perHour, perDay: perDay, hits: map[string][]float64{}}
}

func (r *RateLimiter) Allow(sender string, now float64) bool {
	recent, day := 0, 0
	for _, t := range r.hits[sender] {
		if now-t < 3600 {
			recent++
		}
	}
	for _, ts := range r.hits {
		for _, t := range ts {
			if now-t < 86400 {
				day++
			}
		}
	}
	if recent >= r.perHour || day >= r.perDay {
		return false
	}
	var kept []float64
	for _, t := range r.hits[sender] {
		if now-t < 86400 {
			kept = append(kept, t)
		}
	}
	r.hits[sender] = append(kept, now)
	return true
}

// ---------------------------------------------------------------- answering

func (b *Bridge) mark(name string) {
	path := filepath.Join(b.cfg.MarkDir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	f.Close()
	now := time.Now()
	os.Chtimes(path, now, now)
}

// Handle answers one inbox message if it is from an allowed number and asks something.
func (b *Bridge) Handle(ctx context.Context, msg Message) {
	number := msg.Sender
	if !b.cfg.Allowed[number] {
		b.log.Printf("ignored sender %s", number)
		return
	}
	text := TagFirst(msg.ContentPreview)
	trigger, question := Route(text, b.cfg.SMSPin)
	if trigger == "" {
		tag, _ := TaggedQuestion(text)
		switch {
		case moreWords[strings.TrimRight(strings.ToLower(strings.TrimSpace(text)), ".!")]:
			question = "more" // continue whichever answer is waiting
		case b.cfg.SMSPin == "" && tag != "":
			question = strings.TrimSpace(text)
		default:
			preview := []rune(strings.TrimSpace(text))
			if len(preview) > 40 {
				preview = append(preview[:40], '…')
			}
			b.log.Printf("no trigger word from %s, not answered: %q", number, string(preview))
			return
		}
	}
	if !b.limiter.Allow(number, b.now()) {
		b.log.Printf("rate limit hit for %s; not answering", number)
		return
	}
	b.mark(".busy") // keeps the server awake while answering
	defer func() {
		b.mark(".last_activity")
		os.Remove(filepath.Join(b.cfg.MarkDir, ".busy"))
	}()
	b.answer(ctx, number, trigger, question)
}

func (b *Bridge) reply(ctx context.Context, number, text string) bool {
	b.log.Printf("-> %s: %s", number, text)
	if err := b.link.Send(ctx, number, text); err != nil {
		b.log.Printf("send error: %v", err)
		return false
	}
	return true
}

func (b *Bridge) sendPart(ctx context.Context, number string, saved *pendingAnswer, restart bool) {
	if saved.tagged != nil {
		t := saved.tagged
		index := t.NextPart
		if restart {
			index = 0
		}
		if index >= len(t.Parts) {
			b.reply(ctx, number, "Nothing more to send for that tag.")
		} else if b.reply(ctx, number, t.Parts[index]) {
			t.NextPart = index + 1
			b.saveState()
		}
		return
	}
	if b.reply(ctx, number, saved.legacy.Pending[0]) {
		saved.legacy.Pending = saved.legacy.Pending[1:]
		b.saveState()
	}
}

func (b *Bridge) answer(ctx context.Context, number, trigger, question string) {
	tag, question := TaggedQuestion(question)
	command := strings.TrimRight(strings.ToLower(question), ".!")
	if tag != "" {
		saved := b.senderTags(number)[tag]
		if saved == nil {
			if len(tag) <= 12 {
				b.reply(ctx, number, fmt.Sprintf("Answer #%s was not found.", tag))
			} else {
				b.reply(ctx, number, "Answer tag was not found.")
			}
			return
		}
		if question == "" || moreWords[command] {
			b.sendPart(ctx, number, &pendingAnswer{tagged: saved}, question == "")
			return
		}
		if trigger == "" {
			trigger = saved.Trigger
		}
		b.askAndReply(ctx, number, trigger, question, [][2]string{{saved.Q, saved.A}}, true)
		return
	}

	key := number + "|" + trigger
	switch {
	case moreWords[command]:
		if saved := b.latestPending(number, trigger); saved != nil {
			b.sendPart(ctx, number, saved, false)
		} else {
			b.reply(ctx, number, "Nothing more to send. Ask a new question.")
		}
	case resetWords[command]:
		delete(b.state.Convs, key)
		b.saveState()
		b.reply(ctx, number, fmt.Sprintf("OK, new %s conversation started.", strings.ToUpper(trigger)))
	default:
		b.askAndReply(ctx, number, trigger, question, b.history(key), false)
	}
}

func (b *Bridge) askAndReply(ctx context.Context, number, trigger, question string, history [][2]string,
	referenced bool) {
	b.log.Printf("<- %s [%s, %d earlier]: %s", number, trigger, len(history), question)
	full, err := b.ask(ctx, trigger, question, history)
	if err == nil {
		var first string
		if first, err = b.addTurn(number, trigger, question, full, false); err == nil {
			b.reply(ctx, number, first)
			if !referenced {
				b.remember(question, full)
			}
			return
		}
	}
	b.log.Printf("model error: %v", err)
	if !referenced {
		if cached := b.cachedAnswer(question); cached != "" {
			if first, err := b.addTurn(number, trigger, question, cached, true); err == nil {
				b.reply(ctx, number, first)
				return
			}
		}
		b.reply(ctx, number, "Sorry, the model failed to answer, and there's no saved answer to a similar question.")
		return
	}
	b.reply(ctx, number, "Sorry, the model failed to answer. Try again later.")
}

func (b *Bridge) ask(ctx context.Context, trigger, question string, history [][2]string) (string, error) {
	backend := b.backends[trigger]
	if backend == nil {
		return "", fmt.Errorf("unknown trigger %q", trigger)
	}
	raw, err := backend(ctx, question, history)
	if err != nil {
		return "", err
	}
	full := Shorten(raw, b.cfg.AnswerMaxChars)
	if full == "" {
		return "", errEmptyAnswer
	}
	return full, nil
}

// ---------------------------------------------------------------- polling

// receive waits for texts and tells the watchdog whether the phone answered.
func (b *Bridge) receive(ctx context.Context, wait time.Duration) ([]Message, error) {
	msgs, err := b.link.Receive(ctx, wait)
	if b.watchdog != nil && ctx.Err() == nil {
		b.watchdog.Observe(err == nil)
	}
	return msgs, err
}

// Run answers texts until ctx is cancelled.
func (b *Bridge) Run(ctx context.Context) error {
	if len(b.cfg.NumberErrors) > 0 {
		return errors.New(strings.Join(b.cfg.NumberErrors, "\n"))
	}
	if len(b.cfg.Allowed) == 0 {
		return errors.New("Set ALLOWED_NUMBERS so strangers can't use your SIM.")
	}
	if b.cfg.Companion() {
		if errs := b.cfg.companionConfigurationErrors(); len(errs) > 0 {
			return errors.New(strings.Join(errs, "\n"))
		}
	} else if b.cfg.GatewayURL == "" {
		return errors.New("Set GATEWAY_URL to the gateway phone, e.g. http://100.x.y.z:8080")
	}
	if err := b.link.Start(ctx); err != nil {
		return err
	}
	ntfyErrors := b.cfg.ntfyConfigurationErrors()
	for _, e := range ntfyErrors {
		b.log.Printf("ntfy disabled: %s", e)
	}
	if b.cfg.NtfyTopic != "" && len(ntfyErrors) == 0 {
		b.watchdog = NewWatchdog(b.cfg, b.state, b.saveState, b.log)
	}
	allowed := make([]string, 0, len(b.cfg.Allowed))
	for n := range b.cfg.Allowed {
		allowed = append(allowed, n)
	}
	sort.Strings(allowed)
	fallback, pin := "", "off"
	if b.cfg.GatewayFallbackURL != "" {
		fallback = " (fallback " + b.cfg.GatewayFallbackURL + ")"
	}
	if b.cfg.SMSPin != "" {
		pin = "on"
	}
	source := b.cfg.GatewayURL + fallback
	if b.cfg.Companion() {
		source = "companion app on " + strings.Join(b.cfg.PhoneAddresses(), " or ")
	}
	b.log.Printf("polling %s every %ss; allowed=%s; triggers=%s; pin=%s; limits=%d/h per sender, %d/day",
		source, pyFloat(b.cfg.PollSeconds), pyList(allowed), pyList(Triggers), pin,
		b.cfg.RatePerHour, b.cfg.RatePerDay)
	interval := time.Duration(b.cfg.PollSeconds * float64(time.Second))
	lastErr, failures := "", 0
	for ctx.Err() == nil {
		msgs, err := b.receive(ctx, interval)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			// Log an outage once, not every few seconds, then say when it's over.
			if failures++; err.Error() != lastErr {
				b.log.Printf("poll error: %v", err)
				lastErr = err.Error()
			}
			continue // the next Receive waits before trying again
		}
		if failures > 0 {
			b.log.Printf("poll ok again after %d failed checks", failures)
			lastErr, failures = "", 0
		}
		for _, m := range msgs {
			b.Handle(ctx, m)
			b.link.Done(m.ID)
		}
		b.mark(".last_poll")
	}
	return nil
}

// pyFloat prints a float the way Python's str() does for the polling line (5.0, 1.5).
func pyFloat(v float64) string {
	s := fmt.Sprintf("%g", v)
	if !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return s
}

func pyList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = "'" + s + "'"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
