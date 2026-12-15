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
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ValidBaseURL accepts http(s)://host[:port][/path] without credentials, query or fragment.
func ValidBaseURL(raw string) bool {
	if strings.ContainsFunc(raw, func(r rune) bool { return strings.ContainsRune(" \t\n\r\v\f", r) }) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(raw, "?") ||
		strings.HasSuffix(raw, "#") {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		return err == nil && n > 0 && n <= 65535
	}
	return true
}

// PhonePattern is an international number such as +919876543210.
var PhonePattern = regexp.MustCompile(`^\+[1-9][0-9]{2,14}$`)

// ConfigurationErrors lists everything wrong with the settings, in bridge.py's words.
func (c *Config) ConfigurationErrors() []string {
	errs := append([]string{}, c.NumberErrors...)
	urls := [][2]string{{"OLLAMA_URL", c.OllamaURL}}
	switch c.GatewayMode {
	case "companion":
		errs = append(errs, c.companionConfigurationErrors()...)
	case "smsgateway":
		urls = append(urls, [2]string{"GATEWAY_URL", c.GatewayURL})
		if c.GatewayFallbackURL != "" {
			urls = append(urls, [2]string{"GATEWAY_FALLBACK_URL", c.GatewayFallbackURL})
		}
	default:
		errs = append(errs, "GATEWAY_MODE must be smsgateway or companion")
	}
	for _, u := range urls {
		if !ValidBaseURL(u[1]) {
			errs = append(errs, u[0]+" must be an HTTP(S) base URL")
		}
	}
	if !c.Companion() && (strings.TrimSpace(c.GatewayUser) == "" || strings.TrimSpace(c.GatewayPass) == "" ||
		c.GatewayPass == "CHANGE_ME") {
		errs = append(errs, "Set GATEWAY_USER and GATEWAY_PASS to the gateway account credentials")
	}
	badNumber := len(c.Allowed) == 0
	for n := range c.Allowed {
		if !PhonePattern.MatchString(n) {
			badNumber = true
		}
	}
	if badNumber {
		errs = append(errs, "ALLOWED_NUMBERS must contain numbers with their country codes")
	}
	if strings.TrimSpace(c.OllamaModel) == "" {
		errs = append(errs, "OLLAMA_MODEL must name an installed model")
	}
	for _, m := range []struct {
		name         string
		value, least float64
	}{
		{"MAX_REPLY_CHARS", float64(c.MaxChars), labelRoom + 5}, {"ANSWER_MAX_CHARS", float64(c.AnswerMaxChars), 3},
		{"CACHE_SIZE", float64(c.CacheSize), 1}, {"CONTEXT_TURNS", float64(c.ContextTurns), 1},
		{"CONTEXT_IDLE_MINUTES", c.ContextIdleMinutes, 0}, {"RATE_PER_HOUR", float64(c.RatePerHour), 0},
		{"RATE_PER_DAY", float64(c.RatePerDay), 0},
	} {
		if m.value < m.least {
			errs = append(errs, fmt.Sprintf("%s must be at least %g", m.name, m.least))
		}
	}
	if c.PollSeconds <= 0 {
		errs = append(errs, "POLL_SECONDS must be positive")
	}
	if c.CacheMinSimilarity < 0 || c.CacheMinSimilarity > 1 {
		errs = append(errs, "CACHE_MIN_SIMILARITY must be between 0 and 1")
	}
	return append(errs, c.ntfyConfigurationErrors()...)
}

// TopicPattern is a valid ntfy topic name.
var TopicPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (c *Config) ntfyConfigurationErrors() []string {
	if c.NtfyTopic == "" {
		return nil
	}
	var errs []string
	if !TopicPattern.MatchString(c.NtfyTopic) {
		errs = append(errs, "NTFY_TOPIC must contain only letters, digits, underscores or hyphens (up to 64)")
	}
	if !ValidBaseURL(c.NtfyURL) {
		errs = append(errs, "NTFY_URL must be an HTTPS base URL or a loopback HTTP test URL")
	} else if u, _ := url.Parse(c.NtfyURL); u.Scheme != "https" &&
		u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
		errs = append(errs, "NTFY_URL requires HTTPS outside loopback")
	}
	if c.GatewayAlertMinutes <= 0 {
		errs = append(errs, "GATEWAY_ALERT_MINUTES must be positive")
	}
	return errs
}

// CheckGatewayURL reads one inbox entry. canFallback is true for connection errors only.
func CheckGatewayURL(ctx context.Context, base, user, pass string) (problem string, canFallback bool) {
	var inbox []json.RawMessage
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
	err := httpJSON(ctx, "GET", base+InboxPath("", 1), nil, map[string]string{"Authorization": auth},
		5*time.Second, &inbox)
	var httpErr *HTTPError
	var badJSON *decodeError
	switch {
	case err == nil && inbox == nil:
		return "unexpected inbox response", false
	case err == nil:
		return "", false
	case errors.As(err, &httpErr):
		return fmt.Sprintf("HTTP %d reading inbox", httpErr.Code), false
	case errors.As(err, &badJSON):
		if strings.Contains(badJSON.err.Error(), "cannot unmarshal") {
			return "unexpected inbox response", false
		}
		return "inbox returned invalid JSON", false
	default:
		return "inbox connection failed", true
	}
}

func (b *Bridge) checkGateway(ctx context.Context, base string) (string, bool) {
	return CheckGatewayURL(ctx, base, b.cfg.GatewayUser, b.cfg.GatewayPass)
}

// OllamaModels lists the installed models, or says why it couldn't.
func OllamaModels(ctx context.Context, ollamaURL string) ([]string, string) {
	var data struct {
		Models *[]struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	err := httpJSON(ctx, "GET", ollamaURL+"/api/tags", nil, nil, 5*time.Second, &data)
	var httpErr *HTTPError
	var badJSON *decodeError
	switch {
	case errors.As(err, &httpErr):
		return nil, fmt.Sprintf("HTTP %d listing models", httpErr.Code)
	case errors.As(err, &badJSON) || (err == nil && data.Models == nil):
		return nil, "unexpected model list response"
	case err != nil:
		return nil, "model list connection failed"
	}
	names := []string{}
	for _, m := range *data.Models {
		names = append(names, m.Name)
	}
	return names, ""
}

// ModelInstalled matches Ollama's naming: a model without a tag means ":latest".
func ModelInstalled(model string, names []string) bool {
	if parts := strings.Split(model, "/"); !strings.Contains(parts[len(parts)-1], ":") {
		model += ":latest"
	}
	for _, n := range names {
		if n == model {
			return true
		}
	}
	return false
}

func (b *Bridge) checkOllama(ctx context.Context) string {
	names, problem := OllamaModels(ctx, b.cfg.OllamaURL)
	if problem != "" {
		return problem
	}
	if !ModelInstalled(b.cfg.OllamaModel, names) {
		return "configured model is missing"
	}
	return ""
}

func (b *Bridge) checkClaude(ctx context.Context) string { return CheckClaude(ctx, b.cfg.ClaudeBin) }

// CheckClaude is "" when the Claude Code CLI is installed and signed in, else the reason.
func CheckClaude(ctx context.Context, claudeBin string) string {
	binary, err := exec.LookPath(claudeBin)
	if err != nil {
		return "CLI is missing"
	}
	// A cold start of the CLI (shim lookup, self-update check) can take well over 10 s on the Lenovo.
	ctx, cancel := context.WithTimeout(ctx, claudeCheckSeconds*time.Second)
	defer cancel()
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, binary, "auth", "status")
	cmd.Stdout = &stdout
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return fmt.Sprintf("CLI sign-in status timed out after %d s; run --check again", claudeCheckSeconds)
	}
	var exitErr *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exitErr) {
		return "could not run the CLI"
	}
	var status map[string]any
	if json.Unmarshal(stdout.Bytes(), &status) != nil {
		return "CLI sign-in status was not readable"
	}
	if runErr != nil || status["loggedIn"] != true {
		return "CLI sign-in is unavailable"
	}
	return ""
}

func (b *Bridge) checkNtfy(ctx context.Context) string {
	if b.cfg.NtfyTopic == "" {
		return "SKIP ntfy: gateway notifications disabled"
	}
	var data map[string]any
	if httpJSON(ctx, "GET", b.cfg.NtfyURL+"/v1/health", nil, nil, 5*time.Second, &data) == nil && data["healthy"] == true {
		return "OK ntfy: notification service reachable"
	}
	return "WARN ntfy: notification service health check failed"
}

func (b *Bridge) gatewayReport(ctx context.Context, out io.Writer) bool {
	primaryErr, canFallback := b.checkGateway(ctx, b.cfg.GatewayURL)
	fallbackErr := "not configured"
	if b.cfg.GatewayFallbackURL != "" {
		fallbackErr, _ = b.checkGateway(ctx, b.cfg.GatewayFallbackURL)
	}
	gatewayOK := primaryErr == "" || (canFallback && fallbackErr == "")
	level := "FAIL"
	if gatewayOK {
		level = "WARN"
	}
	if primaryErr != "" {
		fmt.Fprintf(out, "%s gateway primary: %s\n", level, primaryErr)
	} else {
		fmt.Fprintln(out, "OK gateway primary: inbox reachable")
	}
	if b.cfg.GatewayFallbackURL != "" {
		if fallbackErr != "" {
			fmt.Fprintf(out, "%s gateway fallback: %s\n", level, fallbackErr)
		} else {
			fmt.Fprintln(out, "OK gateway fallback: inbox reachable")
		}
	}
	return gatewayOK
}

// PhoneContact describes the companion app's last contact, for check and status.
func PhoneContact(cfg *Config, now time.Time) (string, bool) {
	st := LoadCompanionState(cfg.CompanionFile)
	if st.LastSeen == 0 {
		return "never connected yet", false
	}
	away := now.Sub(time.Unix(0, int64(st.LastSeen*1e9))).Round(time.Second)
	text := fmt.Sprintf("last contact %s ago", away)
	if p := st.Phone; p != nil {
		charging := ""
		if p.Charging {
			charging = " charging"
		}
		via := ""
		if p.Via != "" {
			via = ", via " + p.Via
		}
		text += fmt.Sprintf(" (app %s, battery %d%%%s, %s%s)", p.AppVersion, p.Battery, charging, p.Network, via)
	}
	if n := len(st.Inbox) + len(st.Outbox); n > 0 {
		text += fmt.Sprintf(", %d queued", n)
	}
	return text, away < phoneOfflineAfter
}

func companionReport(out io.Writer, cfg *Config, now time.Time) bool {
	text, ok := PhoneContact(cfg, now)
	level := "OK"
	if !ok {
		level = "FAIL"
	}
	fmt.Fprintf(out, "%s companion app: %s\n", level, text)
	return ok
}

// Check reports configuration and reachability without polling or sending SMS. It returns the exit code.
func (b *Bridge) Check(ctx context.Context, out io.Writer) int {
	if errs := b.cfg.ConfigurationErrors(); len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintf(out, "FAIL configuration: %s\n", e)
		}
		fmt.Fprintln(out, "Load the bridge environment with . ./.env before running --check.")
		return 1
	}
	fmt.Fprintln(out, "OK configuration")

	gatewayOK := true
	if b.cfg.Companion() {
		gatewayOK = companionReport(out, b.cfg, time.Now())
	} else {
		gatewayOK = b.gatewayReport(ctx, out)
	}
	ollamaErr := b.checkOllama(ctx)
	if ollamaErr != "" {
		fmt.Fprintf(out, "FAIL Ollama: %s\n", ollamaErr)
	} else {
		fmt.Fprintln(out, "OK Ollama: configured model is installed")
	}
	if claudeErr := b.checkClaude(ctx); claudeErr != "" {
		fmt.Fprintf(out, "WARN Claude: %s\n", claudeErr)
	} else {
		fmt.Fprintln(out, "OK Claude: CLI is signed in")
	}
	fmt.Fprintln(out, b.checkNtfy(ctx))
	if gatewayOK && ollamaErr == "" {
		return 0
	}
	return 1
}
