// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"context"
	"log"
	"time"
)

const watchdogRetry = 60 * time.Second

// Watchdog sends one ntfy alert per gateway outage and one recovery message, also across restarts.
type Watchdog struct {
	cfg     *Config
	state   *State
	save    func()
	log     *log.Logger
	now     func() float64   // wall clock, stored in the state file
	mono    func() time.Time // retry timing
	retryAt time.Time
}

func NewWatchdog(cfg *Config, state *State, save func(), logger *log.Logger) *Watchdog {
	return &Watchdog{cfg: cfg, state: state, save: save, log: logger, now: epochNow, mono: time.Now}
}

// Observe records one poll: reachable is true when the inbox was read.
func (w *Watchdog) Observe(reachable bool) {
	if reachable {
		if w.state.Incident == nil {
			return
		}
		if w.state.Incident.Alerted && !w.publish("OffPing gateway recovered", "The bridge can read the SMS inbox again.") {
			return
		}
		w.state.Incident = nil
		w.save()
		return
	}
	now := w.now()
	if w.state.Incident == nil {
		w.state.Incident = &Incident{Since: now}
		w.save()
	}
	if w.state.Incident.Alerted || now-w.state.Incident.Since <= w.cfg.GatewayAlertMinutes*60 {
		return
	}
	if w.publish("OffPing gateway unreachable", "The bridge cannot read the SMS inbox.") {
		w.state.Incident.Alerted = true
		w.save()
	}
}

func (w *Watchdog) publish(title, message string) bool {
	now := w.mono()
	if now.Before(w.retryAt) {
		return false
	}
	body := map[string]string{"topic": w.cfg.NtfyTopic, "title": title, "message": message}
	if err := httpJSON(context.Background(), "POST", w.cfg.NtfyURL, body, nil, 5*time.Second, nil); err != nil {
		w.log.Printf("ntfy: gateway notification delivery failed")
		w.retryAt = now.Add(watchdogRetry)
		return false
	}
	w.retryAt = time.Time{}
	w.log.Printf("ntfy: sent '%s'", title) // never log the topic: it is the only secret protecting the alerts
	return true
}
