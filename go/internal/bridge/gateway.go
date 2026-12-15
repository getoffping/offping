// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// HTTPError is an answer with an error status. It came from the server itself, so the
// gateway does not try its fallback address for it.
type HTTPError struct{ Code int }

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP Error %d", e.Code) }

// decodeError means the server answered, but not with JSON.
type decodeError struct{ err error }

func (e *decodeError) Error() string { return "invalid JSON response: " + e.err.Error() }

// httpJSON sends an optional JSON body and decodes a JSON reply (an empty reply decodes to {}).
func httpJSON(ctx context.Context, method, rawURL string, body any, headers map[string]string,
	timeout time.Duration, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return &HTTPError{resp.StatusCode}
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &decodeError{err}
	}
	return nil
}

// Gateway talks to the gateway phone, falling back to a second address if the primary
// can't be reached. Only connection problems (refused, timeout, no route) switch address.
type Gateway struct {
	primary, fallback string
	active            string
	lastPrimaryTry    time.Time
	auth              string
	log               *log.Logger
	now               func() time.Time
}

func NewGateway(cfg *Config, logger *log.Logger) *Gateway {
	token := base64.StdEncoding.EncodeToString([]byte(cfg.GatewayUser + ":" + cfg.GatewayPass))
	return &Gateway{primary: cfg.GatewayURL, fallback: cfg.GatewayFallbackURL, active: cfg.GatewayURL,
		auth: "Basic " + token, log: logger, now: time.Now}
}

func (g *Gateway) urls() []string {
	if g.fallback == "" {
		return []string{g.primary}
	}
	if g.active == g.fallback && g.now().Sub(g.lastPrimaryTry) < primaryRetrySeconds*time.Second {
		return []string{g.fallback} // don't wait on a dead primary every poll
	}
	return []string{g.primary, g.fallback}
}

// Request sends one API call, trying the fallback address on connection errors.
func (g *Gateway) Request(ctx context.Context, method, path string, body any, timeout time.Duration, out any) error {
	var lastErr error
	for _, base := range g.urls() {
		wait := timeout
		if base == g.primary && g.fallback != "" {
			g.lastPrimaryTry = g.now()
			wait = min(timeout, 8*time.Second)
		}
		err := httpJSON(ctx, method, base+path, body, map[string]string{"Authorization": g.auth}, wait, out)
		var httpErr *HTTPError
		var badJSON *decodeError
		if err != nil && !errors.As(err, &httpErr) && !errors.As(err, &badJSON) {
			lastErr = err
			continue
		}
		if err != nil {
			return err
		}
		if base != g.active {
			which := "primary"
			if base == g.fallback {
				which = "fallback"
			}
			g.log.Printf("gateway: now using %s %s", which, base)
			g.active = base
		}
		return nil
	}
	return lastErr
}

// InboxPath is the inbox query: newest SMS since `since` (omitted when empty).
func InboxPath(since string, limit int) string {
	q := "type=SMS&limit=" + strconv.Itoa(limit) // same parameter order as bridge.py
	if since != "" {
		q += "&from=" + url.QueryEscape(since)
	}
	return "/inbox?" + q
}

// Message is one text in the gateway inbox.
type Message struct {
	ID             string `json:"id"`
	Sender         string `json:"sender"`
	ContentPreview string `json:"contentPreview"`
	CreatedAt      string `json:"createdAt"`
}

func (g *Gateway) FetchInbox(ctx context.Context, since string) ([]Message, error) {
	var inbox []Message
	if err := g.Request(ctx, "GET", InboxPath(since, 50), nil, 20*time.Second, &inbox); err != nil {
		var badJSON *decodeError
		if errors.As(err, &badJSON) {
			return nil, errors.New("unexpected gateway inbox response")
		}
		return nil, err
	}
	return inbox, nil
}

func (g *Gateway) SendSMS(ctx context.Context, number, text string) error {
	body := map[string]any{"textMessage": map[string]string{"text": text}, "phoneNumbers": []string{number}}
	return g.Request(ctx, "POST", "/messages", body, 30*time.Second, nil)
}
