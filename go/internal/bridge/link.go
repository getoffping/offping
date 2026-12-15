// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"context"
	"sort"
	"time"
)

// Link is how the bridge reaches the gateway phone: SMS Gateway for Android's local API
// (GATEWAY_MODE=smsgateway, the default) or the OffPing companion app (GATEWAY_MODE=companion).
type Link interface {
	// Start prepares the link (the companion link starts its HTTPS listener).
	Start(ctx context.Context) error
	// Receive waits up to `wait` and returns texts not handled yet. An error means the phone
	// can't be reached right now.
	Receive(ctx context.Context, wait time.Duration) ([]Message, error)
	// Done marks a text as handled, so it is never handed out again.
	Done(id string)
	// Send asks the phone to send one SMS.
	Send(ctx context.Context, number, text string) error
}

// smsGatewayLink polls the phone's inbox, like bridge.py.
type smsGatewayLink struct {
	gateway *Gateway
	since   string
	seen    map[string]string // message id -> createdAt
	started bool
}

func newSMSGatewayLink(g *Gateway) *smsGatewayLink {
	return &smsGatewayLink{gateway: g, seen: map[string]string{},
		since: time.Now().UTC().Format("2006-01-02T15:04:05-07:00")}
}

func (l *smsGatewayLink) Start(context.Context) error { return nil }
func (l *smsGatewayLink) Done(string)                 {}

func (l *smsGatewayLink) Send(ctx context.Context, number, text string) error {
	return l.gateway.SendSMS(ctx, number, text)
}

func (l *smsGatewayLink) Receive(ctx context.Context, wait time.Duration) ([]Message, error) {
	if l.started { // the first check happens at once; later ones after the poll interval
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	l.started = true
	msgs, err := l.gateway.FetchInbox(ctx, l.since)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].CreatedAt < msgs[j].CreatedAt })
	var fresh []Message
	newest := ""
	for _, m := range msgs {
		if _, done := l.seen[m.ID]; !done {
			l.seen[m.ID] = m.CreatedAt
			fresh = append(fresh, m)
		}
		newest = max(newest, m.CreatedAt)
	}
	// Move the window forward so the inbox query never fills up with old texts.
	// Keep same-timestamp ids in `seen` so the overlap isn't answered twice.
	if newest != "" {
		l.since = newest
		for id, t := range l.seen {
			if t < newest {
				delete(l.seen, id)
			}
		}
	}
	return fresh, nil
}
