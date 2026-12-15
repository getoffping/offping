// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

// Package bridge is the Go port of bridge.py: it polls SMS Gateway for Android's inbox,
// answers texts that start with a trigger word, and replies by SMS. It reads the same
// environment variables and the same state files as the Python bridge, so either can run.
package bridge

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds every setting. Field comments name the environment variable.
type Config struct {
	GatewayURL          string // GATEWAY_URL, e.g. http://100.x.y.z:8080
	GatewayFallbackURL  string // GATEWAY_FALLBACK_URL, used only when GATEWAY_URL can't be reached
	GatewayUser         string // GATEWAY_USER
	GatewayPass         string // GATEWAY_PASS
	NtfyTopic           string // NTFY_TOPIC (secret; empty disables gateway alerts)
	NtfyURL             string // NTFY_URL
	GatewayAlertMinutes float64
	Allowed             map[string]bool // ALLOWED_NUMBERS
	OllamaURL           string
	OllamaModel         string
	OllamaKeepAlive     string
	ClaudeBin           string
	AiproModel          string
	AiproEffort         string
	CodexBin            string
	CodexModel          string
	MaxChars            int // MAX_REPLY_CHARS: one SMS reply (2 GSM-7 segments)
	AnswerMaxChars      int // ANSWER_MAX_CHARS: whole answer, split into parts
	CacheFile           string
	CacheSize           int
	CacheMinSimilarity  float64
	PollSeconds         float64
	ContextTurns        int
	ContextIdleMinutes  float64
	StateFile           string
	MarkDir             string // MARK_DIR: where the sleeper looks for signal files
	SMSPin              string
	RatePerHour         int
	RatePerDay          int

	// Companion app (GATEWAY_MODE=companion): the phone connects to this server instead.
	GatewayMode   string // GATEWAY_MODE: smsgateway (default) or companion
	PhoneListen   string // PHONE_LISTEN: host:port[,host:port] the companion app connects to, preferred first
	PhoneCertFile string // server certificate the app pins (phone-cert.pem)
	PhoneKeyFile  string // its private key (phone-key.pem, 0600)
	PairingFile   string // hash of the app's token (phone-pairing.json, 0600)
	CompanionFile string // queues and last contact (companion.json, 0600)

	NumberErrors []string // invalid numeric settings, reported by check and at startup
}

const (
	primaryRetrySeconds = 60 // while on the fallback, try the primary again this often
	labelRoom           = 20 // room for " (10/12, text MORE)" (19 chars) plus a margin
	tagLimit            = 50
	claudeCheckSeconds  = 30
)

// HomeDir is the folder that holds the state files by default: the folder of the
// executable, like bridge.py uses its own folder. OFFPING_DIR overrides it.
func HomeDir() string {
	if dir := os.Getenv("OFFPING_DIR"); dir != "" {
		return dir
	}
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}

// SettingsFile is the settings file offping reads on its own: OFFPING_ENV, else .env in HomeDir.
func SettingsFile() string {
	if path := os.Getenv("OFFPING_ENV"); path != "" {
		return path
	}
	return filepath.Join(HomeDir(), ".env")
}

// ParseEnvFile reads KEY=value lines, as written by `offping setup` and sourced by the Python service:
// blank lines and # comments are skipped, a leading "export " is allowed, and single- or double-quoted
// values are unquoted.
func ParseEnvFile(data string) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			continue
		}
		value = strings.TrimSpace(value)
		if n := len(value); n >= 2 && value[0] == '\'' && value[n-1] == '\'' {
			value = strings.ReplaceAll(value[1:n-1], `'\''`, `'`)
		} else if n >= 2 && value[0] == '"' && value[n-1] == '"' {
			value = strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\$`, `$`).Replace(value[1 : n-1])
		}
		values[key] = value
	}
	return values
}

// FileOrEnv looks a setting up in the process environment first, then in the settings file, so a
// service that already loaded the file (or a one-off override) wins.
func FileOrEnv(path string) func(string) (string, bool) {
	file := map[string]string{}
	if data, err := os.ReadFile(path); err == nil {
		file = ParseEnvFile(string(data))
	}
	return func(name string) (string, bool) {
		if v, ok := os.LookupEnv(name); ok {
			return v, true
		}
		v, ok := file[name]
		return v, ok
	}
}

// LoadConfig reads the environment exactly as bridge.py does (nil means the process environment).
func LoadConfig(lookupEnv func(string) (string, bool)) *Config {
	env := func(name, def string) string {
		if v, ok := lookup(lookupEnv, name); ok {
			return v
		}
		return def
	}
	c := &Config{}
	intSetting := func(name string, def int) int {
		raw, ok := lookup(lookupEnv, name)
		if !ok {
			return def
		}
		v, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			c.NumberErrors = append(c.NumberErrors, name+" must be an integer")
			return def
		}
		return v
	}
	floatSetting := func(name string, def float64) float64 {
		raw, ok := lookup(lookupEnv, name)
		if !ok {
			return def
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
			c.NumberErrors = append(c.NumberErrors, name+" must be a finite number")
			return def
		}
		return v
	}
	home := HomeDir()
	c.GatewayURL = strings.TrimRight(env("GATEWAY_URL", ""), "/")
	c.GatewayFallbackURL = strings.TrimRight(env("GATEWAY_FALLBACK_URL", ""), "/")
	c.GatewayUser = env("GATEWAY_USER", "sms")
	c.GatewayPass = env("GATEWAY_PASS", "")
	c.NtfyTopic = strings.TrimSpace(env("NTFY_TOPIC", ""))
	c.NtfyURL = strings.TrimRight(env("NTFY_URL", "https://ntfy.sh"), "/")
	c.GatewayAlertMinutes = 10
	if c.NtfyTopic != "" {
		c.GatewayAlertMinutes = floatSetting("GATEWAY_ALERT_MINUTES", 10)
	}
	c.Allowed = map[string]bool{}
	for _, n := range strings.Split(env("ALLOWED_NUMBERS", ""), ",") {
		if n = strings.TrimSpace(n); n != "" {
			c.Allowed[n] = true
		}
	}
	c.OllamaURL = strings.TrimRight(env("OLLAMA_URL", "http://localhost:11434"), "/")
	c.OllamaModel = env("OLLAMA_MODEL", "qwen3:4b-instruct")
	c.OllamaKeepAlive = env("OLLAMA_KEEP_ALIVE", "24h") // avoid ~30 s cold loads
	c.ClaudeBin = env("CLAUDE_BIN", "claude")
	c.AiproModel = env("AIPRO_MODEL", "claude-haiku-5-5")
	c.AiproEffort = env("AIPRO_EFFORT", "medium")
	c.CodexBin = env("CODEX_BIN", "codex")
	c.CodexModel = env("CODEX_MODEL", "")
	c.MaxChars = intSetting("MAX_REPLY_CHARS", 300)
	c.AnswerMaxChars = intSetting("ANSWER_MAX_CHARS", 900)
	c.CacheFile = env("CACHE_FILE", filepath.Join(home, "answer_cache.json"))
	c.CacheSize = intSetting("CACHE_SIZE", 500)
	c.CacheMinSimilarity = floatSetting("CACHE_MIN_SIMILARITY", 0.5)
	c.PollSeconds = floatSetting("POLL_SECONDS", 5)
	c.ContextTurns = intSetting("CONTEXT_TURNS", 6)
	c.ContextIdleMinutes = floatSetting("CONTEXT_IDLE_MINUTES", 30)
	c.StateFile = env("STATE_FILE", filepath.Join(home, "conversations.json"))
	c.MarkDir = env("MARK_DIR", home)
	// Security: SMS sender numbers can be spoofed, so an optional PIN proves the text is really yours.
	c.SMSPin = strings.TrimSpace(env("SMS_PIN", ""))
	c.RatePerHour = intSetting("RATE_PER_HOUR", 20)
	c.RatePerDay = intSetting("RATE_PER_DAY", 100)
	c.GatewayMode = strings.ToLower(strings.TrimSpace(env("GATEWAY_MODE", "smsgateway")))
	c.PhoneListen = strings.TrimSpace(env("PHONE_LISTEN", ""))
	c.PhoneCertFile = filepath.Join(home, "phone-cert.pem")
	c.PhoneKeyFile = filepath.Join(home, "phone-key.pem")
	c.PairingFile = filepath.Join(home, "phone-pairing.json")
	c.CompanionFile = filepath.Join(home, "companion.json")
	return c
}

func lookup(lookupEnv func(string) (string, bool), name string) (string, bool) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	return lookupEnv(name)
}

// System is the instruction every backend gets.
func (c *Config) System() string {
	return fmt.Sprintf("You answer questions sent by SMS. Reply in plain text, no markdown, no emoji, "+
		"in at most %d characters, most important point first. Be direct. Use the earlier messages in the "+
		"conversation for context when the question refers to them.", c.AnswerMaxChars)
}

// Companion is true when the OffPing companion app is the gateway.
func (c *Config) Companion() bool { return c.GatewayMode == "companion" }

// PhoneAddresses lists PHONE_LISTEN's addresses in the app's order of preference (e.g. home Wi-Fi, then
// Tailscale).
func (c *Config) PhoneAddresses() []string {
	var out []string
	for _, a := range strings.Split(c.PhoneListen, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}
