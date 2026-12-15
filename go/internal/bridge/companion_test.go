// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func companionConfig(t *testing.T) *Config {
	dir := t.TempDir()
	cfg := testConfig(t, "")
	cfg.GatewayMode, cfg.PhoneListen = "companion", "127.0.0.1:0"
	cfg.PhoneCertFile = filepath.Join(dir, "phone-cert.pem")
	cfg.PhoneKeyFile = filepath.Join(dir, "phone-key.pem")
	cfg.PairingFile = filepath.Join(dir, "phone-pairing.json")
	cfg.CompanionFile = filepath.Join(dir, "companion.json")
	cfg.PollSeconds = 0.2
	return cfg
}

// pairLine splits offping://host:port#token.fingerprint.
func pairLine(t *testing.T, cfg *Config) (token, fingerprint string) {
	line, err := Pair(cfg, "127.0.0.1:8443", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(line, "offping://127.0.0.1:8443#") {
		t.Fatalf("pairing line %q", line)
	}
	secret := strings.SplitN(line, "#", 2)[1]
	token, fingerprint, _ = strings.Cut(secret, ".")
	return token, fingerprint
}

// fakePhone talks to the server the way the Android app will: pinned TLS plus a bearer token.
type fakePhone struct {
	t      *testing.T
	base   string
	token  string
	client *http.Client
}

func pinnedClient(fingerprint string) *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, // replaced by the pin check below, like the app
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || CertFingerprint(cs.PeerCertificates[0].Raw) != fingerprint {
				return errors.New("certificate does not match the pairing")
			}
			return nil
		},
	}}}
}

func (p *fakePhone) do(method, path string, body any) (int, map[string]any) {
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, p.base+path, reader)
	req.Header.Set("Authorization", "Bearer "+p.token)
	resp, err := p.client.Do(req)
	if err != nil {
		p.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (p *fakePhone) text(id, sender, body string) []any {
	code, out := p.do("POST", "/v1/phone/received", map[string]any{"messages": []map[string]string{
		{"id": id, "sender": sender, "body": body, "received_at": time.Now().UTC().Format(time.RFC3339)}}})
	if code != 200 {
		p.t.Fatalf("received: %d %v", code, out)
	}
	return out["stored"].([]any)
}

// takeReplies long-polls once and returns the replies as id -> text.
func (p *fakePhone) takeReplies(wait int) map[string]string {
	code, out := p.do("GET", fmt.Sprintf("/v1/phone/outbox?wait=%d", wait), nil)
	if code != 200 {
		p.t.Fatalf("outbox: %d", code)
	}
	replies := map[string]string{}
	for _, m := range out["messages"].([]any) {
		item := m.(map[string]any)
		replies[item["id"].(string)] = item["text"].(string)
	}
	return replies
}

func (p *fakePhone) report(id, state, reason string) {
	if code, _ := p.do("POST", "/v1/phone/sent", map[string]any{"reports": []map[string]string{
		{"id": id, "state": state, "error": reason}}}); code != 200 {
		p.t.Fatalf("sent: %d", code)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestCompanionRoundTrip(t *testing.T) {
	cfg := companionConfig(t)
	token, fingerprint := pairLine(t, cfg)
	logs := &syncBuffer{}
	b := New(cfg, log.New(logs, "", 0))
	b.backends["ai"] = func(_ context.Context, q string, _ [][2]string) (string, error) { return "echo: " + q, nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()
	link := b.link.(*companionLink)
	for i := 0; link.Addr() == "" && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	phone := &fakePhone{t: t, base: "https://" + link.Addr(), token: token, client: pinnedClient(fingerprint)}

	// A wrong token and a wrong certificate pin are both refused.
	intruder := &fakePhone{t: t, base: phone.base, token: "not-the-token", client: phone.client}
	if code, _ := intruder.do("POST", "/v1/phone/hello", map[string]any{}); code != 401 {
		t.Fatalf("wrong token got %d", code)
	}
	if _, err := pinnedClient("wrong-fingerprint").Get(phone.base + "/v1/phone/outbox"); err == nil {
		t.Fatal("a client with another pin connected")
	}

	if code, out := phone.do("POST", "/v1/phone/hello", map[string]any{"app_version": "0.1", "battery": 71,
		"charging": true, "network": "wifi"}); code != 200 || out["protocol"] != 1.0 {
		t.Fatalf("hello: %d %v", code, out)
	}
	if stored := phone.text("41", me, "AI hello there"); len(stored) != 1 || stored[0] != "41" {
		t.Fatalf("stored %v", stored)
	}
	replies := phone.takeReplies(10)
	if len(replies) != 1 {
		t.Fatalf("replies %v", replies)
	}
	for id, text := range replies {
		if text != "echo: hello there #1" {
			t.Fatalf("reply text %q", text)
		}
		phone.report(id, "sent", "")
		phone.report(id, "delivered", "")
	}

	// The same SMS pushed again (lost acknowledgement) is confirmed but not answered twice;
	// a stranger is ignored.
	phone.text("41", me, "AI hello there")
	phone.text("42", "+911111111111", "AI hi")
	if again := phone.takeReplies(1); len(again) != 0 {
		t.Fatalf("answered a repeat or a stranger: %v", again)
	}
	// A failed send is reported back to the bridge.
	phone.text("43", me, "AI second")
	for id := range phone.takeReplies(10) {
		phone.report(id, "failed", "no signal")
	}
	time.Sleep(300 * time.Millisecond)
	out := logs.String()
	for _, want := range []string{"companion: listening on https://", "companion: phone connected",
		"<- " + me + " [ai, 0 earlier]: hello there", "ignored sender +911111111111",
		"companion: phone failed to send", "send error: the phone could not send it: no signal"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, token) {
		t.Error("the token appeared in the log")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	st := LoadCompanionState(cfg.CompanionFile)
	if len(st.Inbox) != 0 || len(st.Outbox) != 0 || st.Phone == nil || st.Phone.Battery != 71 {
		t.Fatalf("final state: %+v", st)
	}
	if text, ok := PhoneContact(cfg, time.Now()); !ok || !strings.Contains(text, "battery 71% charging, wifi") {
		t.Fatalf("contact: %q %v", text, ok)
	}
}

// handler calls an endpoint directly (no TLS), for the queue tests.
func handler(l *companionLink, method, path, token string, body any) map[string]any {
	data, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	l.routes().ServeHTTP(rec, req)
	out := map[string]any{}
	json.NewDecoder(rec.Body).Decode(&out)
	return out
}

func TestCompanionQueuesSurviveRestart(t *testing.T) {
	cfg := companionConfig(t)
	token, _ := pairLine(t, cfg)
	logger := log.New(io.Discard, "", 0)
	first := newCompanionLink(cfg, logger)
	first.check, _ = tokenChecker(cfg)
	handler(first, "POST", "/v1/phone/received", token, map[string]any{"messages": []map[string]string{
		{"id": "7", "sender": me, "body": "AI question before a crash", "received_at": "2026-12-13T10:00:00Z"}}})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := first.Send(ctx, me, "reply while the phone is away"); err == nil {
		t.Fatal("Send should report that the reply is still queued")
	}

	second := newCompanionLink(cfg, logger) // a restart
	second.check, _ = tokenChecker(cfg)
	msgs, err := second.Receive(context.Background(), 10*time.Millisecond)
	if err != nil || len(msgs) != 1 || msgs[0].ContentPreview != "AI question before a crash" {
		t.Fatalf("inbox after restart: %v %v", msgs, err)
	}
	second.Done(msgs[0].ID)
	out := handler(second, "GET", "/v1/phone/outbox?wait=0", token, nil)
	if got := out["messages"].([]any); len(got) != 1 || got[0].(map[string]any)["text"] != "reply while the phone is away" {
		t.Fatalf("outbox after restart: %v", out)
	}
	if st := LoadCompanionState(cfg.CompanionFile); len(st.Inbox) != 0 || len(st.Outbox) != 1 {
		t.Fatalf("state: %+v", st)
	}
}

func TestCompanionOfflineAndConfig(t *testing.T) {
	cfg := companionConfig(t)
	l := newCompanionLink(cfg, log.New(io.Discard, "", 0))
	if _, err := l.Receive(context.Background(), time.Millisecond); err != errPhoneNeverSeen {
		t.Fatalf("never seen: %v", err)
	}
	l.st.LastSeen = float64(time.Now().Add(-10*time.Minute).UnixNano()) / 1e9
	l.online = true
	if _, err := l.Receive(context.Background(), time.Millisecond); err != errPhoneOffline {
		t.Fatalf("offline: %v", err)
	}
	if errs := strings.Join(cfg.ConfigurationErrors(), "|"); !strings.Contains(errs, "isn't paired yet") ||
		strings.Contains(errs, "GATEWAY_URL") || strings.Contains(errs, "GATEWAY_PASS") {
		t.Fatalf("unpaired companion config errors: %s", errs)
	}
	pairLine(t, cfg)
	for listen, ok := range map[string]bool{"127.0.0.1:8443": true, ":8443": false, "100.64.0.1": false, "": false,
		"192.168.1.50:8443, 100.64.0.1:8443": true, "192.168.1.50:8443,:8443": false} {
		cfg.PhoneListen = listen
		if got := len(cfg.companionConfigurationErrors()) == 0; got != ok {
			t.Errorf("PHONE_LISTEN %q accepted=%v, want %v", listen, got, ok)
		}
	}
	cfg.GatewayMode = "carrier-pigeon"
	if !strings.Contains(strings.Join(cfg.ConfigurationErrors(), "|"), "GATEWAY_MODE must be") {
		t.Error("unknown mode accepted")
	}
}

// Two addresses (home Wi-Fi first, Tailscale second): one pairing line lists both, the server listens on
// every one it can, retries one that isn't available yet, and records which one the app used.
func TestCompanionSeveralAddresses(t *testing.T) {
	cfg := companionConfig(t)
	line, err := Pair(cfg, "192.168.1.50:8443, 100.64.0.1:8443", false)
	if err != nil || !strings.HasPrefix(line, "offping://192.168.1.50:8443,100.64.0.1:8443#") {
		t.Fatalf("pairing line %q (%v)", line, err)
	}
	if _, err := Pair(cfg, "a:1,b:1,c:1,d:1,e:1", false); err == nil {
		t.Fatal("five addresses accepted")
	}
	token, fingerprint, _ := strings.Cut(strings.SplitN(line, "#", 2)[1], ".")

	// Two free ports on loopback, plus an address this machine doesn't have (TEST-NET-1).
	var ports []string
	for range 2 {
		probe, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ports = append(ports, probe.Addr().String())
		probe.Close()
	}
	cfg.PhoneListen = ports[0] + ",192.0.2.1:8443," + ports[1]
	logs := &syncBuffer{}
	l := newCompanionLink(cfg, log.New(logs, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := l.Start(ctx); err != nil {
		t.Fatalf("one unavailable address must not stop the others: %v", err)
	}
	if !strings.Contains(logs.String(), "can't listen on 192.0.2.1:8443 yet") {
		t.Fatalf("missing retry note: %s", logs.String())
	}
	for _, address := range ports {
		phone := &fakePhone{t: t, base: "https://" + address, token: token, client: pinnedClient(fingerprint)}
		if code, _ := phone.do("POST", "/v1/phone/hello", map[string]any{"app_version": "0.3.0", "battery": 50}); code != 200 {
			t.Fatalf("hello via %s: HTTP %d", address, code)
		}
		l.mu.Lock()
		via := l.st.Phone.Via
		l.mu.Unlock()
		if via != address {
			t.Fatalf("via = %q, want %q", via, address)
		}
	}
	if !strings.Contains(logs.String(), "phone now connects via "+ports[1]) {
		t.Fatalf("switch not logged: %s", logs.String())
	}

	cfg.PhoneListen = "192.0.2.1:8443"
	if err := newCompanionLink(cfg, log.New(io.Discard, "", 0)).Start(ctx); err == nil {
		t.Fatal("no usable address must be an error")
	}
}

// Pairing again while the server runs: the new line works at once, the old one stops working.
func TestCompanionPairAgainWithoutRestart(t *testing.T) {
	cfg := companionConfig(t)
	oldToken, fingerprint := pairLine(t, cfg)
	logs := &syncBuffer{}
	l := newCompanionLink(cfg, log.New(logs, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	base := "https://" + l.Addr()
	hello := func(token string) int {
		code, _ := (&fakePhone{t: t, base: base, token: token, client: pinnedClient(fingerprint)}).do(
			"POST", "/v1/phone/hello", map[string]any{"app_version": "0.3.0"})
		return code
	}
	if code := hello(oldToken); code != 200 {
		t.Fatalf("first pairing: HTTP %d", code)
	}
	time.Sleep(20 * time.Millisecond) // a visibly newer file time on coarse file systems
	newToken, _ := pairLine(t, cfg)
	if code := hello(newToken); code != 200 {
		t.Fatalf("new pairing without a restart: HTTP %d", code)
	}
	if code := hello(oldToken); code != 401 {
		t.Fatalf("old pairing still accepted: HTTP %d", code)
	}
	if !strings.Contains(logs.String(), "loaded the new pairing") {
		t.Fatalf("reload not logged: %s", logs.String())
	}
}
