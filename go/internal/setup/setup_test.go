// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package setup

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getoffping/offping/go/internal/bridge"
)

const goodPass = "a-long-random-gateway-password"

func fakeServers(t *testing.T) (gateway, ollama *httptest.Server) {
	gateway = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, _ := r.BasicAuth(); user != "sms" || pass != goodPass {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte("[]"))
	}))
	ollama = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"models": [{"name": "other:latest"}]}`))
	}))
	t.Cleanup(gateway.Close)
	t.Cleanup(ollama.Close)
	return gateway, ollama
}

type recorder struct{ calls []string }

func (r *recorder) run(name string, args ...string) error {
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	return nil
}

func options(t *testing.T, dir, input string, rec *recorder) (*Options, *bytes.Buffer) {
	exe := filepath.Join(t.TempDir(), "offping-build")
	os.WriteFile(exe, []byte("#!/bin/sh\necho fake offping\n"), 0o755)
	out := &bytes.Buffer{}
	return &Options{Dir: dir, In: strings.NewReader(input), Out: out, Exe: exe, GOOS: "linux", Home: t.TempDir(),
		User: "tester", UID: 501, Service: true, Run: rec.run,
		Output: func(string, ...string) (string, error) { return "Linger=no\n", nil }}, out
}

func TestFirstSetupTestsEachStepAndInstallsService(t *testing.T) {
	gateway, ollama := fakeServers(t)
	dir := filepath.Join(t.TempDir(), "offping")
	os.MkdirAll(dir, 0o700)
	// Keys setup doesn't ask about must survive.
	os.WriteFile(filepath.Join(dir, ".env"), []byte("export OLLAMA_URL="+ollama.URL+"\nexport CLAUDE_BIN=no-such-claude\n"), 0o600)
	address := strings.TrimPrefix(gateway.URL, "http://")
	input := strings.Join([]string{
		"2",                           // SMS Gateway for Android
		address, "", "wrong-password", // gateway: address without http://, default user, wrong password
		"y",                   // try again
		address, "", goodPass, // right password this time
		"",                // no fallback
		"+91 99999 99999", // allowed number, with spaces
		"",                // no PIN
		"",                // default model
		"y",               // download it
		"y",               // alerts on
		"",                // start the service
	}, "\n") + "\n"
	rec := &recorder{}
	o, out := options(t, dir, input, rec)
	if err := Run(context.Background(), o); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, out)
	}
	transcript := out.String()
	for _, want := range []string{"Problem: wrong username or password.", "OK: the gateway's inbox is reachable.",
		"Not installed. AIPRO is optional",
		"subscribe to this topic", "sudo loginctl enable-linger tester", "AI ping"} {
		if !strings.Contains(transcript, want) {
			t.Errorf("transcript lacks %q", want)
		}
	}
	if strings.Contains(transcript, goodPass) {
		t.Error("the password was printed")
	}

	envPath := filepath.Join(dir, ".env")
	info, err := os.Stat(envPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file: %v %v", err, info)
	}
	data, _ := os.ReadFile(envPath)
	values := bridge.ParseEnvFile(string(data))
	want := map[string]string{"GATEWAY_URL": gateway.URL, "GATEWAY_USER": "sms", "GATEWAY_PASS": goodPass,
		"ALLOWED_NUMBERS": "+919999999999", "OLLAMA_MODEL": DefaultModel, "OLLAMA_URL": ollama.URL,
		"CLAUDE_BIN": "no-such-claude"}
	for k, v := range want {
		if values[k] != v {
			t.Errorf("%s = %q, want %q", k, values[k], v)
		}
	}
	if !bridge.TopicPattern.MatchString(values["NTFY_TOPIC"]) || len(values["NTFY_TOPIC"]) < 30 {
		t.Errorf("weak or invalid ntfy topic %q", values["NTFY_TOPIC"])
	}
	if _, err := os.Stat(envPath + ".bak"); err != nil {
		t.Error("previous settings were not backed up")
	}
	// The written file configures the bridge without errors.
	cfg := bridge.LoadConfig(func(k string) (string, bool) { v, ok := values[k]; return v, ok })
	if errs := cfg.ConfigurationErrors(); len(errs) > 0 {
		t.Errorf("written settings don't pass the check: %v", errs)
	}

	if info, err := os.Stat(filepath.Join(dir, "offping")); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("binary not installed: %v", err)
	}
	unit, err := os.ReadFile(ServiceFile("linux", o.Home))
	if err != nil || !strings.Contains(string(unit), "ExecStart="+dir+"/offping run") ||
		!strings.Contains(string(unit), "Conflicts=sms-bridge.service") {
		t.Errorf("service file: %v\n%s", err, unit)
	}
	calls := strings.Join(rec.calls, " | ")
	if calls != "ollama pull "+DefaultModel+" | systemctl --user daemon-reload | systemctl --user enable --now offping" {
		t.Errorf("commands run: %s", calls)
	}
}

func TestRerunKeepsEverythingWithEnter(t *testing.T) {
	gateway, ollama := fakeServers(t)
	dir := t.TempDir()
	original := strings.Join([]string{
		"export GATEWAY_URL=" + gateway.URL, "export GATEWAY_USER=sms", "export GATEWAY_PASS='" + goodPass + "'",
		"export ALLOWED_NUMBERS=+919999999999", "export OLLAMA_URL=" + ollama.URL, "export OLLAMA_MODEL=other",
		"export NTFY_TOPIC=offping-existing-topic-1234567890", "export CLAUDE_BIN=no-such-claude",
	}, "\n") + "\n"
	os.WriteFile(filepath.Join(dir, ".env"), []byte(original), 0o600)
	rec := &recorder{}
	o, out := options(t, dir, strings.Repeat("\n", 12), rec)
	o.Service = false
	if err := Run(context.Background(), o); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, out)
	}
	data, _ := os.ReadFile(filepath.Join(dir, ".env"))
	before := bridge.ParseEnvFile(original)
	after := bridge.ParseEnvFile(string(data))
	for k, v := range before {
		if after[k] != v {
			t.Errorf("%s changed from %q to %q", k, v, after[k])
		}
	}
	if !strings.Contains(out.String(), "OK: other is installed.") || len(rec.calls) != 0 {
		t.Errorf("unexpected run: %v\n%s", rec.calls, out)
	}
}

func TestNormalizeAndQuoteRoundTrip(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.50": "http://192.168.1.50:8080", "100.64.0.2:8080/": "http://100.64.0.2:8080",
		"https://gw.example:443": "https://gw.example:443", "http://[fd7a::1]": "http://[fd7a::1]:8080", "": "",
	} {
		if got := NormalizeGatewayURL(in); got != want {
			t.Errorf("NormalizeGatewayURL(%q) = %q, want %q", in, got, want)
		}
	}
	for _, v := range []string{"plain", "with space", `quote ' and " and $HOME and \ backslash`, "+91,+44"} {
		got := bridge.ParseEnvFile("export K=" + envQuote(v) + "\n")["K"]
		if got != v {
			t.Errorf("round trip %q -> %q", v, got)
		}
	}
}

func TestCompanionSetupPairsAndShowsTheLine(t *testing.T) {
	_, ollama := fakeServers(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env"), []byte("export OLLAMA_URL="+ollama.URL+"\nexport CLAUDE_BIN=no-such-claude\n"), 0o600)
	input := strings.Join([]string{
		"1",                 // OffPing Gateway app
		"127.0.0.1:8443",    // address the phone connects to
		"+919999999999", "", // number, no PIN
		"other", // an installed model
		"n",     // no alerts
	}, "\n") + "\n"
	rec := &recorder{}
	o, out := options(t, dir, input, rec)
	o.Service = false
	if err := Run(context.Background(), o); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, out)
	}
	data, _ := os.ReadFile(filepath.Join(dir, ".env"))
	values := bridge.ParseEnvFile(string(data))
	if values["GATEWAY_MODE"] != "companion" || values["PHONE_LISTEN"] != "127.0.0.1:8443" || values["GATEWAY_URL"] != "" {
		t.Fatalf("settings: %v", values)
	}
	for _, f := range []string{"phone-cert.pem", "phone-key.pem", "phone-pairing.json"} {
		if info, err := os.Stat(filepath.Join(dir, f)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v", f, err)
		}
	}
	if !strings.Contains(out.String(), "offping://127.0.0.1:8443#") {
		t.Fatalf("pairing line not shown:\n%s", out)
	}
	cfg := bridge.LoadConfig(func(k string) (string, bool) { v, ok := values[k]; return v, ok })
	cfg.PhoneCertFile, cfg.PhoneKeyFile = filepath.Join(dir, "phone-cert.pem"), filepath.Join(dir, "phone-key.pem")
	cfg.PairingFile = filepath.Join(dir, "phone-pairing.json")
	if errs := cfg.ConfigurationErrors(); len(errs) > 0 {
		t.Errorf("written settings don't pass the check: %v", errs)
	}
}
