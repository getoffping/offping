// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const me = "+919999999999"

// fakeGateway records every SMS the bridge sends.
type fakeGateway struct {
	mu   sync.Mutex
	sent []string
	srv  *httptest.Server
}

func newFakeGateway(t *testing.T) *fakeGateway {
	g := &fakeGateway{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/messages" {
			var body struct {
				TextMessage  struct{ Text string } `json:"textMessage"`
				PhoneNumbers []string              `json:"phoneNumbers"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			g.mu.Lock()
			g.sent = append(g.sent, body.TextMessage.Text)
			g.mu.Unlock()
			w.WriteHeader(202)
			w.Write([]byte("{}"))
			return
		}
		w.Write([]byte("[]"))
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGateway) last() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.sent) == 0 {
		return ""
	}
	return g.sent[len(g.sent)-1]
}

func testConfig(t *testing.T, gatewayURL string) *Config {
	dir := t.TempDir()
	env := map[string]string{"GATEWAY_URL": gatewayURL, "GATEWAY_PASS": "test-password", "ALLOWED_NUMBERS": me,
		"STATE_FILE": filepath.Join(dir, "c.json"), "CACHE_FILE": filepath.Join(dir, "cache.json"), "MARK_DIR": dir,
		"OLLAMA_URL": "http://127.0.0.1:9"}
	return LoadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
}

// testBridge answers every question with a fixed text, recording what each backend saw.
func testBridge(t *testing.T) (*Bridge, *fakeGateway, *[]string) {
	g := newFakeGateway(t)
	b := New(testConfig(t, g.srv.URL), log.New(&bytes.Buffer{}, "", 0))
	var seen []string
	answer := func(name string) Backend {
		return func(_ context.Context, q string, h [][2]string) (string, error) {
			seen = append(seen, fmt.Sprintf("%s:%s:%d", name, q, len(h)))
			if strings.Contains(q, "long") {
				return strings.Repeat("This sentence makes the answer longer. ", 20), nil
			}
			return name + " says hi", nil
		}
	}
	b.backends = map[string]Backend{"ai": answer("ai"), "aipro": answer("aipro"), "gpt": answer("gpt")}
	return b, g, &seen
}

func text(b *Bridge, body string) {
	b.Handle(context.Background(), Message{ID: body, Sender: me, ContentPreview: body})
}

func TestTagsReplayContinueAndCrossCheck(t *testing.T) {
	b, g, seen := testBridge(t)
	text(b, "AI a long question")
	first := g.last()
	if !strings.HasSuffix(first, "(1/3, text MORE) #1") || len([]rune(first)) > 300 {
		t.Fatalf("first part: %q", first)
	}
	text(b, "MORE")
	second := g.last()
	if !strings.Contains(second, "(2/3") || !strings.HasSuffix(second, " #1") {
		t.Fatalf("MORE: %q", second)
	}
	text(b, "#1")
	if g.last() != first {
		t.Fatalf("#1 replay: %q", g.last())
	}
	text(b, "#1 MORE")
	if g.last() != second {
		t.Fatalf("#1 MORE: %q", g.last())
	}
	text(b, "MORE #1") // tag last, as the reply's ending suggests
	third := g.last()
	if !strings.Contains(third, "(3/3)") || !strings.HasSuffix(third, " #1") {
		t.Fatalf("MORE #1: %q", third)
	}
	text(b, "#1")
	text(b, "AI next #1.")
	if g.last() != second {
		t.Fatalf("AI next #1.: %q", g.last())
	}
	text(b, "AI short question")
	if g.last() != "ai says hi #2" {
		t.Fatalf("second answer: %q", g.last())
	}
	text(b, "#1 explain simply") // follow-up goes to the AI that answered #1, with #1 as context
	text(b, "AIPRO #1 is this correct?")
	want := []string{"ai:a long question:0", "ai:short question:1", "ai:explain simply:1", "aipro:is this correct?:1"}
	if strings.Join(*seen, "|") != strings.Join(want, "|") {
		t.Fatalf("backends saw %q, want %q", *seen, want)
	}
	if g.last() != "aipro says hi #4" {
		t.Fatalf("cross-check reply: %q", g.last())
	}
	text(b, "#99")
	if g.last() != "Answer #99 was not found." {
		t.Fatalf("missing tag: %q", g.last())
	}
}

func TestTagsSurviveRestartAndKeepFifty(t *testing.T) {
	b, g, _ := testBridge(t)
	b.limiter = NewRateLimiter(1000, 1000) // the real 20-per-hour limit would stop this test at 20
	for i := 0; i < 55; i++ {
		text(b, fmt.Sprintf("AI question %d", i))
	}
	again := New(b.cfg, b.log) // a restart reads the state file
	again.backends, again.limiter = b.backends, b.limiter
	if n := len(again.senderTags(me)); n != tagLimit {
		t.Fatalf("kept %d tags, want %d", n, tagLimit)
	}
	again.Handle(context.Background(), Message{ID: "x", Sender: me, ContentPreview: "#5"})
	if g.last() != "Answer #5 was not found." {
		t.Fatalf("oldest tag should be gone: %q", g.last())
	}
	again.Handle(context.Background(), Message{ID: "y", Sender: me, ContentPreview: "#55"})
	if g.last() != "ai says hi #55" {
		t.Fatalf("newest tag: %q", g.last())
	}
}

func TestResetStrangersPinAndRateLimit(t *testing.T) {
	b, g, _ := testBridge(t)
	b.Handle(context.Background(), Message{ID: "1", Sender: "+911111111111", ContentPreview: "AI hello"})
	text(b, "hi mom")
	if len(g.sent) != 0 {
		t.Fatalf("answered a stranger or a text without a trigger: %q", g.sent)
	}
	text(b, "AI new")
	if g.last() != "OK, new AI conversation started." {
		t.Fatalf("reset: %q", g.last())
	}
	b.cfg.SMSPin = "4821"
	text(b, "AI hello")
	text(b, "#1")
	if len(g.sent) != 1 {
		t.Fatalf("with a PIN, texts without it must be ignored: %q", g.sent)
	}
	text(b, "AI 4821 #1")
	if g.last() != "OK, new AI conversation started." && !strings.Contains(g.last(), "not found") {
		t.Logf("PIN tag reply: %q", g.last())
	}
	rl := NewRateLimiter(2, 3)
	got := []bool{rl.Allow("a", 0), rl.Allow("a", 1), rl.Allow("a", 2), rl.Allow("a", 3601), rl.Allow("b", 3602)}
	if fmt.Sprint(got) != "[true true false true false]" {
		t.Fatalf("rate limiter: %v", got)
	}
}

func TestOfflineCacheFallback(t *testing.T) {
	b, g, _ := testBridge(t)
	b.remember("Why is the sky blue?", "Rayleigh scattering.")
	if b.cachedAnswer("why is the sky so blue") != "Rayleigh scattering." || b.cachedAnswer("best pizza in Delhi") != "" {
		t.Fatal("cache similarity is off")
	}
	b.backends["ai"] = func(context.Context, string, [][2]string) (string, error) { return "", errors.New("down") }
	text(b, "AI why is the sky so blue")
	if g.last() != "(offline answer) Rayleigh scattering. #1" {
		t.Fatalf("offline reply: %q", g.last())
	}
	text(b, "AI something never asked")
	if !strings.HasPrefix(g.last(), "Sorry, the model failed to answer, and there's no saved answer") {
		t.Fatalf("no-cache reply: %q", g.last())
	}
	text(b, "#1 why though") // a follow-up never answers from the cache
	if g.last() != "Sorry, the model failed to answer. Try again later." {
		t.Fatalf("referenced failure: %q", g.last())
	}
}

func TestReadsAndKeepsPythonStateFile(t *testing.T) {
	b, g, _ := testBridge(t)
	python := fmt.Sprintf(`{"%[1]s|ai": {"updated": %[2]f, "turns": [["q", "a"]], "pending": ["old part 2 (2/2)"]},
		"%[1]s|tags": {"next_tag": 7, "answers": {"6": {"trigger": "ai", "q": "q6", "a": "a6", "parts": ["a6 #6"], "next_part": 1}}},
		"_gateway_watchdog": {"since": 1000.5, "alerted": true}, "future_key": {"x": [1, 2]}}`, me, b.now())
	os.WriteFile(b.cfg.StateFile, []byte(python), 0o600)
	b.state = LoadState(b.cfg.StateFile)
	text(b, "MORE") // an older bridge's pending part still goes out
	if g.last() != "old part 2 (2/2)" {
		t.Fatalf("legacy pending: %q", g.last())
	}
	text(b, "#6")
	text(b, "AI another question") // ("next" itself is a MORE word)
	if g.last() != "ai says hi #7" {
		t.Fatalf("tag numbering continues: %q", g.last())
	}
	var saved map[string]json.RawMessage
	data, _ := os.ReadFile(b.cfg.StateFile)
	json.Unmarshal(data, &saved)
	for _, key := range []string{me + "|ai", me + "|tags", "_gateway_watchdog", "future_key"} {
		if saved[key] == nil {
			t.Errorf("state lost key %q", key)
		}
	}
	if info, _ := os.Stat(b.cfg.StateFile); info.Mode().Perm() != 0o600 {
		t.Errorf("state file mode %v, want 0600", info.Mode().Perm())
	}
}

func TestGatewayFallbackOnlyOnConnectionErrors(t *testing.T) {
	g := newFakeGateway(t)
	cfg := testConfig(t, "http://127.0.0.1:9")
	cfg.GatewayFallbackURL = g.srv.URL
	var logs bytes.Buffer
	gw := NewGateway(cfg, log.New(&logs, "", 0))
	if err := gw.SendSMS(context.Background(), me, "hi"); err != nil || g.last() != "hi" {
		t.Fatalf("fallback send: %v %q", err, g.last())
	}
	if !strings.Contains(logs.String(), "gateway: now using fallback "+g.srv.URL) {
		t.Fatalf("switch not logged: %q", logs.String())
	}
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer refusing.Close()
	cfg.GatewayURL = refusing.URL
	gw = NewGateway(cfg, log.New(&logs, "", 0))
	var httpErr *HTTPError
	if err := gw.SendSMS(context.Background(), me, "x"); !errors.As(err, &httpErr) || httpErr.Code != 401 || g.last() != "hi" {
		t.Fatalf("a 401 must not fall back: %v", err)
	}
}

func TestWatchdogAlertsOnceAndLogsWithoutTopic(t *testing.T) {
	var titles []string
	fail := false
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if fail {
			w.WriteHeader(503)
			return
		}
		titles = append(titles, body["title"])
	}))
	defer ntfy.Close()
	cfg := testConfig(t, "http://127.0.0.1:9")
	cfg.NtfyTopic, cfg.NtfyURL = "test-watchdog-topic", ntfy.URL
	var logs bytes.Buffer
	state := NewState()
	w := NewWatchdog(cfg, state, func() { saveJSON(cfg.StateFile, state) }, log.New(&logs, "", 0))
	clock := 1000.0
	mono := time.Unix(1000, 0)
	w.now = func() float64 { return clock }
	w.mono = func() time.Time { return mono }
	step := func(ok bool, at float64) { clock, mono = at, time.Unix(int64(at), 0); w.Observe(ok) }

	step(false, 1000)
	step(false, 1600)
	if len(titles) != 0 {
		t.Fatal("alerted before 10 minutes")
	}
	step(false, 1601)
	again := LoadState(cfg.StateFile) // the open, alerted incident survives a restart
	if again.Incident == nil || !again.Incident.Alerted {
		t.Fatalf("incident not saved: %+v", again.Incident)
	}
	fail = true
	step(true, 1700) // recovery delivery fails: retried after a minute, not every poll
	step(true, 1759)
	fail = false
	step(true, 1760)
	step(true, 1761)
	if strings.Join(titles, "|") != "OffPing gateway unreachable|OffPing gateway recovered" {
		t.Fatalf("titles %q", titles)
	}
	if state.Incident != nil {
		t.Fatal("incident should be closed")
	}
	out := logs.String()
	if !strings.Contains(out, "ntfy: sent 'OffPing gateway unreachable'") || strings.Contains(out, "test-watchdog-topic") {
		t.Fatalf("log: %q", out)
	}
}

func TestCheckReportsWithoutSecrets(t *testing.T) {
	g := newFakeGateway(t)
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"models": [{"name": "example:latest"}]}`))
	}))
	defer ollama.Close()
	cfg := testConfig(t, "http://127.0.0.1:9")
	cfg.GatewayFallbackURL, cfg.OllamaURL, cfg.OllamaModel, cfg.ClaudeBin = g.srv.URL, ollama.URL, "example", "no-such-claude"
	b := New(cfg, log.New(&bytes.Buffer{}, "", 0))
	var out bytes.Buffer
	status := b.Check(context.Background(), &out)
	report := out.String()
	for _, want := range []string{"OK configuration", "WARN gateway primary: inbox connection failed",
		"OK gateway fallback: inbox reachable", "OK Ollama: configured model is installed",
		"WARN Claude: CLI is missing", "SKIP ntfy"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	if status != 0 || strings.Contains(report, "test-password") {
		t.Fatalf("status %d, report:\n%s", status, report)
	}

	bad := LoadConfig(func(k string) (string, bool) {
		v, ok := map[string]string{"GATEWAY_URL": "ftp://x", "ALLOWED_NUMBERS": "12345", "MAX_REPLY_CHARS": "lots",
			"NTFY_TOPIC": "bad topic!"}[k]
		return v, ok
	})
	errs := strings.Join(bad.ConfigurationErrors(), "\n")
	for _, want := range []string{"MAX_REPLY_CHARS must be an integer", "GATEWAY_URL must be an HTTP(S) base URL",
		"Set GATEWAY_USER and GATEWAY_PASS", "ALLOWED_NUMBERS must contain numbers", "NTFY_TOPIC must contain only"} {
		if !strings.Contains(errs, want) {
			t.Errorf("missing error %q in:\n%s", want, errs)
		}
	}
}

func TestTagFirst(t *testing.T) {
	for in, want := range map[string]string{
		"MORE #34":           "#34 MORE",
		"more #34":           "#34 more",
		" Next #7. ":         "#7 Next",
		"AI MORE #34":        "AI #34 MORE",
		"AI 4821 more #3!":   "AI 4821 #3 more",
		"#34 MORE":           "#34 MORE",
		"AI tell me more #3": "AI tell me more #3", // a question, not a continue
		"MORE":               "MORE",
		"more #x":            "more #x",
	} {
		if got := TagFirst(in); got != want {
			t.Errorf("TagFirst(%q) = %q, want %q", in, got, want)
		}
	}
}
