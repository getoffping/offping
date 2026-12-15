// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Protocol v1 between the OffPing companion app and the server (docs/COMPANION_APP.md):
//
//	POST /v1/phone/hello     heartbeat with app, battery and network details
//	POST /v1/phone/received  received SMS; the answer lists the ids the server stored
//	GET  /v1/phone/outbox    long-poll for replies to send (?wait=seconds, at most 60)
//	POST /v1/phone/sent      sent / delivered / failed reports
//
// Every request carries "Authorization: Bearer <token>" over TLS that the app pins at pairing.

const (
	phoneOfflineAfter = 150 * time.Second // no request for this long: the phone counts as unreachable
	outboxLease       = 120 * time.Second // a reply handed to the phone but not reported is offered again
	sendWait          = 90 * time.Second  // how long Send waits for the phone's "sent" report
	seenLimit         = 500               // phone message ids remembered to ignore repeats
	maxBody           = 1 << 20
	maxBatch          = 100
)

// PhoneInfo is what the app reports in its heartbeat.
type PhoneInfo struct {
	AppVersion string `json:"app_version"`
	Battery    int    `json:"battery"`
	Charging   bool   `json:"charging"`
	Network    string `json:"network"`
	SIM        string `json:"sim,omitempty"`
	Via        string `json:"via,omitempty"` // set by the server: the address the app reached it on
}

type outItem struct {
	ID      string  `json:"id"`
	To      string  `json:"to"`
	Text    string  `json:"text"`
	Created float64 `json:"created"`
	Offered float64 `json:"offered,omitempty"`
}

// CompanionState is persisted in companion.json (0600): nothing is lost across restarts.
type CompanionState struct {
	LastSeen float64    `json:"last_seen"`
	Phone    *PhoneInfo `json:"phone,omitempty"`
	Seen     []string   `json:"seen_ids"`
	Inbox    []Message  `json:"inbox"`  // received, not handled yet
	Outbox   []*outItem `json:"outbox"` // replies the phone hasn't reported as sent
}

// LoadCompanionState reads companion.json (empty if missing).
func LoadCompanionState(path string) *CompanionState {
	st := &CompanionState{}
	if data, err := os.ReadFile(path); err == nil {
		json.Unmarshal(data, st)
	}
	return st
}

type sendResult struct {
	ok  bool
	err string
}

type companionLink struct {
	cfg        *Config
	log        *log.Logger
	mu         sync.Mutex
	st         *CompanionState
	handed     map[string]bool
	inboxCh    chan struct{}
	outboxCh   chan struct{} // closed and replaced to wake every long-poll
	waiters    map[string]chan sendResult
	checkMu    sync.Mutex
	check      func(string) bool
	pairedAt   time.Time // modification time of the pairing file that check was read from
	now        func() time.Time
	online     bool
	lastSave   time.Time
	lastReject time.Time
	addr       string // where the first listener ended up (tests use port 0)
	via        string // the server address the app's latest request arrived on
}

func newCompanionLink(cfg *Config, logger *log.Logger) *companionLink {
	l := &companionLink{cfg: cfg, log: logger, st: LoadCompanionState(cfg.CompanionFile), handed: map[string]bool{},
		inboxCh: make(chan struct{}, 1), outboxCh: make(chan struct{}), waiters: map[string]chan sendResult{},
		now: time.Now}
	l.online = l.sinceSeen() < phoneOfflineAfter
	return l
}

func (l *companionLink) sinceSeen() time.Duration {
	if l.st.LastSeen == 0 {
		return time.Duration(1<<62 - 1)
	}
	return l.now().Sub(time.Unix(0, int64(l.st.LastSeen*1e9)))
}

// save writes companion.json; call with mu held.
func (l *companionLink) save() {
	l.lastSave = l.now()
	if err := saveJSON(l.cfg.CompanionFile, l.st); err != nil {
		l.log.Printf("companion: could not save the queues: %v", err)
	}
}

func (l *companionLink) Start(ctx context.Context) error {
	check, err := tokenChecker(l.cfg)
	if err != nil {
		return fmt.Errorf("companion app not paired (%v): run `offping pair`", err)
	}
	l.check = check
	if info, err := os.Stat(l.cfg.PairingFile); err == nil {
		l.pairedAt = info.ModTime()
	}
	cert, err := tls.LoadX509KeyPair(l.cfg.PhoneCertFile, l.cfg.PhoneKeyFile)
	if err != nil {
		return fmt.Errorf("companion certificate: %w (run `offping pair`)", err)
	}
	srv := &http.Server{
		Handler:           l.routes(),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, WriteTimeout: 75 * time.Second,
		ErrorLog: log.New(&limitedLog{out: l.log, prefix: "companion: "}, "", 0), // TLS errors, at most one a minute
	}
	// Every PHONE_LISTEN address gets a listener. One that isn't available yet (Wi-Fi or Tailscale still coming
	// up after boot) is retried in the background, so the other one keeps working meanwhile.
	listening := 0
	var firstErr error
	for _, address := range l.cfg.PhoneAddresses() {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			l.log.Printf("companion: can't listen on %s yet (%v); retrying every 30 s", address, err)
			go l.listenLater(ctx, srv, address)
			continue
		}
		l.serve(srv, listener, cert)
		listening++
	}
	if listening == 0 {
		return fmt.Errorf("companion: can't listen on %s: %w", l.cfg.PhoneListen, firstErr)
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	l.mu.Lock()
	queued := len(l.st.Inbox) + len(l.st.Outbox)
	l.mu.Unlock()
	if queued > 0 {
		l.log.Printf("companion: %d queued message(s) from before the restart", queued)
	}
	return nil
}

func (l *companionLink) serve(srv *http.Server, listener net.Listener, cert tls.Certificate) {
	l.mu.Lock()
	if l.addr == "" {
		l.addr = listener.Addr().String()
	}
	l.mu.Unlock()
	go srv.ServeTLS(listener, "", "")
	l.log.Printf("companion: listening on https://%s (certificate %s…)", listener.Addr(), CertFingerprint(cert.Certificate[0])[:12])
}

func (l *companionLink) listenLater(ctx context.Context, srv *http.Server, address string) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		listener, err := net.Listen("tcp", address)
		if err != nil {
			continue
		}
		if ctx.Err() != nil {
			listener.Close()
			return
		}
		l.serve(srv, listener, srv.TLSConfig.Certificates[0])
		return
	}
}

// Addr is where the first listener runs (useful when PHONE_LISTEN used port 0).
func (l *companionLink) Addr() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.addr
}

// limitedLog passes on at most one server error line a minute (handshake failures, scanners).
type limitedLog struct {
	out    *log.Logger
	prefix string
	mu     sync.Mutex
	last   time.Time
}

func (l *limitedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.last) > time.Minute {
		l.last = time.Now()
		l.out.Printf("%s%s", l.prefix, strings.TrimSpace(string(p)))
	}
	return len(p), nil
}

var errPhoneNeverSeen = errors.New("companion app has not connected yet")
var errPhoneOffline = errors.New("companion app not connected")

func (l *companionLink) Receive(ctx context.Context, wait time.Duration) ([]Message, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		l.mu.Lock()
		var fresh []Message
		for _, m := range l.st.Inbox {
			if !l.handed[m.ID] {
				l.handed[m.ID] = true
				fresh = append(fresh, m)
			}
		}
		l.mu.Unlock()
		if len(fresh) > 0 {
			return fresh, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-l.inboxCh:
			continue
		case <-timer.C:
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		switch away := l.sinceSeen(); {
		case away < phoneOfflineAfter:
			return nil, nil
		case l.st.LastSeen == 0:
			return nil, errPhoneNeverSeen
		default:
			if l.online {
				l.online = false
				l.log.Printf("companion: no contact from the phone for %d s", int(away.Seconds()))
			}
			return nil, errPhoneOffline
		}
	}
}

func (l *companionLink) Done(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, m := range l.st.Inbox {
		if m.ID == id {
			l.st.Inbox = append(l.st.Inbox[:i], l.st.Inbox[i+1:]...)
			break
		}
	}
	delete(l.handed, id)
	l.save()
}

func randomID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "out-" + hex.EncodeToString(b)
}

// Send queues a reply and waits for the phone's report. A reply the phone hasn't taken yet stays
// queued and goes out when the phone is back; Send then reports an error so the caller knows.
func (l *companionLink) Send(ctx context.Context, number, text string) error {
	item := &outItem{ID: randomID(), To: number, Text: text, Created: float64(l.now().UnixNano()) / 1e9}
	done := make(chan sendResult, 1)
	l.mu.Lock()
	l.st.Outbox = append(l.st.Outbox, item)
	l.waiters[item.ID] = done
	l.save()
	close(l.outboxCh)
	l.outboxCh = make(chan struct{})
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.waiters, item.ID)
		l.mu.Unlock()
	}()
	timer := time.NewTimer(sendWait)
	defer timer.Stop()
	select {
	case r := <-done:
		if !r.ok {
			return fmt.Errorf("the phone could not send it: %s", firstNonEmptyString(r.err, "unknown error"))
		}
		return nil
	case <-timer.C:
		return errors.New("the phone hasn't sent it yet; it stays queued")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------- HTTP side

func (l *companionLink) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/phone/hello", l.auth(l.hello))
	mux.HandleFunc("POST /v1/phone/received", l.auth(l.received))
	mux.HandleFunc("GET /v1/phone/outbox", l.auth(l.outbox))
	mux.HandleFunc("POST /v1/phone/sent", l.auth(l.sent))
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// tokenOK checks a token. When it doesn't match and the pairing file changed since it was read (a new
// `offping pair`), the new pairing is loaded first, so pairing again needs no restart.
func (l *companionLink) tokenOK(token string) bool {
	l.checkMu.Lock()
	defer l.checkMu.Unlock()
	if l.check(token) {
		return true
	}
	info, err := os.Stat(l.cfg.PairingFile)
	if err != nil || info.ModTime().Equal(l.pairedAt) {
		return false
	}
	check, err := tokenChecker(l.cfg)
	if err != nil {
		return false
	}
	l.check, l.pairedAt = check, info.ModTime()
	l.log.Printf("companion: loaded the new pairing (the previous line no longer works)")
	return l.check(token)
}

// auth checks the token and records the contact; failures get a bare 401 and no detail.
func (l *companionLink) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !l.tokenOK(strings.TrimSpace(token)) {
			l.mu.Lock()
			if l.now().Sub(l.lastReject) > time.Minute { // at most one line a minute
				l.lastReject = l.now()
				l.log.Printf("companion: refused a request from %s with an unknown token (pair the app again with the newest line)", r.RemoteAddr)
			}
			l.mu.Unlock()
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		l.mu.Lock()
		l.st.LastSeen = float64(l.now().UnixNano()) / 1e9
		if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok && a.String() != l.via {
			if l.via != "" {
				l.log.Printf("companion: phone now connects via %s", a)
			}
			l.via = a.String()
		}
		if !l.online {
			l.online = true
			l.log.Printf("companion: phone connected")
		}
		if l.now().Sub(l.lastSave) > 30*time.Second {
			l.save() // keeps last_seen fresh for `offping status` without a write per request
		}
		l.mu.Unlock()
		next(w, r)
	}
}

func (l *companionLink) hello(w http.ResponseWriter, r *http.Request) {
	var info PhoneInfo
	if err := json.NewDecoder(r.Body).Decode(&info); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad hello"})
		return
	}
	l.mu.Lock()
	info.Via = l.via
	l.st.Phone = &info
	pending := len(l.st.Outbox)
	l.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"protocol": 1, "outbox": pending})
}

type phoneSMS struct {
	ID         string `json:"id"`
	Sender     string `json:"sender"`
	Body       string `json:"body"`
	ReceivedAt string `json:"received_at"`
	SIM        string `json:"sim,omitempty"`
}

func (l *companionLink) received(w http.ResponseWriter, r *http.Request) {
	var batch struct {
		Messages []phoneSMS `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&batch); err != nil || len(batch.Messages) > maxBatch {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad batch"})
		return
	}
	stored := []string{}
	l.mu.Lock()
	seen := map[string]bool{}
	for _, id := range l.st.Seen {
		seen[id] = true
	}
	for _, m := range batch.Messages {
		if m.ID == "" || len(m.ID) > 100 {
			continue
		}
		stored = append(stored, m.ID) // a repeat is confirmed again, so the phone can drop it
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		l.st.Seen = append(l.st.Seen, m.ID)
		l.st.Inbox = append(l.st.Inbox, Message{ID: "phone:" + m.ID, Sender: m.Sender, ContentPreview: m.Body,
			CreatedAt: m.ReceivedAt})
	}
	if len(l.st.Seen) > seenLimit {
		l.st.Seen = l.st.Seen[len(l.st.Seen)-seenLimit:]
	}
	l.save()
	l.mu.Unlock()
	select {
	case l.inboxCh <- struct{}{}:
	default:
	}
	writeJSON(w, http.StatusOK, map[string]any{"stored": stored})
}

func (l *companionLink) outbox(w http.ResponseWriter, r *http.Request) {
	wait := 55
	if v, err := strconv.Atoi(r.URL.Query().Get("wait")); err == nil && v >= 0 {
		wait = min(v, 60)
	}
	deadline := time.NewTimer(time.Duration(wait) * time.Second)
	defer deadline.Stop()
	for {
		l.mu.Lock()
		now := float64(l.now().UnixNano()) / 1e9
		out := []map[string]string{}
		for _, item := range l.st.Outbox {
			if item.Offered == 0 || now-item.Offered > outboxLease.Seconds() {
				item.Offered = now
				out = append(out, map[string]string{"id": item.ID, "to": item.To, "text": item.Text})
			}
		}
		if len(out) > 0 {
			l.save()
		}
		changed := l.outboxCh
		l.mu.Unlock()
		if len(out) > 0 {
			writeJSON(w, http.StatusOK, map[string]any{"messages": out})
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			writeJSON(w, http.StatusOK, map[string]any{"messages": out})
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (l *companionLink) sent(w http.ResponseWriter, r *http.Request) {
	var batch struct {
		Reports []struct {
			ID    string `json:"id"`
			State string `json:"state"`
			Error string `json:"error"`
		} `json:"reports"`
	}
	if err := json.NewDecoder(r.Body).Decode(&batch); err != nil || len(batch.Reports) > maxBatch {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad reports"})
		return
	}
	l.mu.Lock()
	for _, rep := range batch.Reports {
		if rep.State != "sent" && rep.State != "failed" {
			continue // "delivered" needs no action: the reply already left the queue when it was sent
		}
		for i, item := range l.st.Outbox {
			if item.ID != rep.ID {
				continue
			}
			l.st.Outbox = append(l.st.Outbox[:i], l.st.Outbox[i+1:]...)
			if rep.State == "failed" {
				l.log.Printf("companion: phone failed to send %s: %s", rep.ID, rep.Error)
			}
			if waiter := l.waiters[rep.ID]; waiter != nil {
				waiter <- sendResult{ok: rep.State == "sent", err: rep.Error}
			}
			break
		}
	}
	l.save()
	l.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
