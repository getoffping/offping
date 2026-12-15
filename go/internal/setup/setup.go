// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

// Package setup is `offping setup`: a guided first-time setup that tests each piece as it goes,
// writes the settings file and installs the background service.
package setup

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/getoffping/offping/go/internal/bridge"
	"github.com/getoffping/offping/go/internal/qrterm"
)

const (
	DefaultModel = "qwen3:4b-instruct"
	ServiceName  = "offping"
	LaunchdLabel = "com.offping.bridge"
)

// Options lets tests replace everything that touches the real machine.
type Options struct {
	Dir     string // install folder: binary, settings, memory files
	In      io.Reader
	Out     io.Writer
	Exe     string // the running binary, copied into Dir
	GOOS    string
	Home    string
	User    string
	UID     int
	Service bool // offer to install and start the background service
	// Run runs a helper program (systemctl, launchctl, ollama) with its output shown to the user.
	Run func(name string, args ...string) error
	// Output runs a helper program and returns its output (loginctl).
	Output func(name string, args ...string) (string, error)
	// Secret reads a line without echo; nil reads a normal line (tests).
	Secret func(*bufio.Reader) (string, error)
}

// Defaults fills in the real machine.
func Defaults(dir string, service bool) *Options {
	home, _ := os.UserHomeDir()
	exe, _ := os.Executable()
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	o := &Options{Dir: dir, In: os.Stdin, Out: os.Stdout, Exe: exe, GOOS: goos(), Home: home,
		User: os.Getenv("USER"), UID: os.Getuid(), Service: service}
	o.Run = func(name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}
	o.Output = func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).Output()
		return string(out), err
	}
	if isTerminal(os.Stdin) {
		o.Secret = readHidden
	}
	return o
}

type wizard struct {
	*Options
	ctx     context.Context
	in      *bufio.Reader
	values  map[string]string // the settings file, including keys setup doesn't ask about
	order   []string
	pairing string // companion mode: the pairing line to show at the end
}

func (w *wizard) say(format string, args ...any) { fmt.Fprintf(w.Out, format+"\n", args...) }

func (w *wizard) line() (string, error) {
	text, err := w.in.ReadString('\n')
	if err != nil && (err != io.EOF || text == "") {
		return "", errors.New("setup cancelled (no more input)")
	}
	return strings.TrimSpace(text), nil
}

// ask shows the current value in [brackets]; Enter keeps it.
func (w *wizard) ask(question, current string) (string, error) {
	if current != "" {
		fmt.Fprintf(w.Out, "%s [%s]: ", question, current)
	} else {
		fmt.Fprintf(w.Out, "%s: ", question)
	}
	answer, err := w.line()
	if err != nil || answer == "" {
		return current, err
	}
	return answer, nil
}

func (w *wizard) askSecret(question, current string) (string, error) {
	if current != "" {
		fmt.Fprintf(w.Out, "%s [Enter keeps the current one]: ", question)
	} else {
		fmt.Fprintf(w.Out, "%s: ", question)
	}
	var answer string
	var err error
	if w.Secret != nil {
		answer, err = w.Secret(w.in)
		fmt.Fprintln(w.Out)
	} else {
		answer, err = w.line()
	}
	if err != nil || answer == "" {
		return current, err
	}
	return answer, nil
}

func (w *wizard) yes(question string, def bool) (bool, error) {
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	fmt.Fprintf(w.Out, "%s %s: ", question, hint)
	answer, err := w.line()
	if err != nil || answer == "" {
		return def, err
	}
	return strings.HasPrefix(strings.ToLower(answer), "y"), nil
}

func (w *wizard) set(key, value string) {
	if _, ok := w.values[key]; !ok {
		w.order = append(w.order, key)
	}
	w.values[key] = value
}

// NormalizeGatewayURL turns "192.168.1.50" or "100.64.0.2:8080/" into "http://192.168.1.50:8080".
func NormalizeGatewayURL(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	scheme, rest, _ := strings.Cut(raw, "://")
	host, path, _ := strings.Cut(rest, "/")
	if !strings.Contains(strings.TrimPrefix(host, "["), ":") || strings.HasSuffix(host, "]") {
		host += ":8080"
	}
	if path != "" {
		return scheme + "://" + host + "/" + path
	}
	return scheme + "://" + host
}

// Run is the whole guided setup.
func Run(ctx context.Context, o *Options) error {
	w := &wizard{Options: o, ctx: ctx, in: bufio.NewReader(o.In), values: map[string]string{}}
	envPath := filepath.Join(o.Dir, ".env")
	existing, _ := os.ReadFile(envPath)
	w.values = bridge.ParseEnvFile(string(existing))
	for k := range w.values {
		w.order = append(w.order, k)
	}
	sort.Strings(w.order)

	w.say("OffPing setup: AI by SMS, no internet needed on your phone.")
	w.say("Install folder: %s (settings, memory and the program live here)", o.Dir)
	if len(existing) > 0 {
		w.say("Existing settings found; press Enter to keep each current value.")
	}
	w.say("")
	steps := []func() error{w.connection, w.numbers, w.ollama, w.claude, w.alerts}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
		w.say("")
	}
	if err := w.write(envPath, existing); err != nil {
		return err
	}
	if err := w.copyBinary(); err != nil {
		return err
	}
	if o.Service {
		if err := w.service(); err != nil {
			return err
		}
	}
	if w.pairing != "" {
		w.showPairing()
	}
	allowed := strings.Split(w.values["ALLOWED_NUMBERS"], ",")[0]
	w.say("")
	w.say("Done. From %s, text the gateway phone:  AI ping", allowed)
	w.say("Check on it any time with:  %s status", filepath.Join(o.Dir, "offping"))
	return nil
}

// connection asks how the gateway phone talks to this computer.
func (w *wizard) connection() error {
	w.say("1. Gateway phone")
	w.say("   1) OffPing Gateway app (recommended): the phone connects to this computer; no open port on the phone.")
	w.say("   2) SMS Gateway for Android: this computer polls the phone's local server.")
	current := "1"
	if w.values["GATEWAY_URL"] != "" && w.values["GATEWAY_MODE"] != "companion" {
		current = "2"
	}
	for {
		choice, err := w.ask("   Choose 1 or 2", current)
		if err != nil {
			return err
		}
		switch strings.TrimSpace(choice) {
		case "1":
			return w.companion()
		case "2":
			w.set("GATEWAY_MODE", "smsgateway")
			return w.gateway()
		}
		w.say("   Type 1 or 2.")
	}
}

// LocalAddresses lists this computer's home-network (private) and Tailscale IPv4 addresses.
func LocalAddresses() (lan, tailnet []string) {
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.To4() == nil {
				continue
			}
			ip := ipnet.IP.To4()
			switch {
			case ip[0] == 100 && ip[1]&0xc0 == 64:
				tailnet = append(tailnet, ip.String())
			case ip.IsPrivate():
				lan = append(lan, ip.String())
			}
		}
	}
	return lan, tailnet
}

func (w *wizard) companion() error {
	w.set("GATEWAY_MODE", "companion")
	lan, tailnet := LocalAddresses()
	w.say("   The phone connects to this computer: its home Wi-Fi address works at home, its Tailscale address")
	w.say("   (100.x.y.z) from anywhere. Give both, home first, separated by a comma: the app uses home Wi-Fi when")
	w.say("   it can and Tailscale when it's away.")
	if len(lan) > 0 {
		w.say("   Home network: %s", strings.Join(lan, ", "))
	}
	if len(tailnet) > 0 {
		w.say("   Tailscale:    %s", strings.Join(tailnet, ", "))
	}
	def := w.values["PHONE_LISTEN"]
	if def == "" {
		var both []string
		if len(lan) > 0 {
			both = append(both, lan[0]+":8443")
		}
		if len(tailnet) > 0 {
			both = append(both, tailnet[0]+":8443")
		}
		def = strings.Join(both, ",")
	}
	for {
		address, err := w.ask("   Address the phone connects to (host:port)", def)
		if err != nil {
			return err
		}
		var parts []string
		valid := true
		for _, a := range strings.Split(address, ",") {
			if a = strings.TrimSpace(a); a == "" {
				continue
			}
			if !strings.Contains(a, ":") {
				a += ":8443"
			}
			if host, port, err := net.SplitHostPort(a); err != nil || host == "" || port == "" {
				valid = false
			}
			parts = append(parts, a)
		}
		if !valid || len(parts) == 0 || len(parts) > 4 {
			w.say("   Use host:port, e.g. 192.168.1.50:8443, or two separated by a comma")
			continue
		}
		address = strings.Join(parts, ",")
		w.set("PHONE_LISTEN", address)
		cfg := &bridge.Config{PhoneCertFile: filepath.Join(w.Dir, "phone-cert.pem"),
			PhoneKeyFile: filepath.Join(w.Dir, "phone-key.pem"), PairingFile: filepath.Join(w.Dir, "phone-pairing.json")}
		if err := os.MkdirAll(w.Dir, 0o700); err != nil {
			return err
		}
		line, err := bridge.Pair(cfg, address, false)
		if err != nil {
			return err
		}
		w.pairing = line
		w.say("   Paired: the pairing code is shown at the end, after the service starts.")
		if _, err := exec.LookPath("ufw"); w.GOOS == "linux" && err == nil {
			said := false
			for _, a := range strings.Split(address, ",") {
				host, port, _ := net.SplitHostPort(a)
				ip := net.ParseIP(host).To4()
				if ip == nil {
					continue
				}
				if !said {
					w.say("   If the ufw firewall is on, let the phone in once (needs your password):")
					said = true
				}
				if ip[0] == 100 && ip[1]&0xc0 == 64 {
					w.say("   sudo ufw allow in on tailscale0 to any port %s proto tcp", port)
				} else {
					w.say("   sudo ufw allow from %d.%d.%d.0/24 to any port %s proto tcp", ip[0], ip[1], ip[2], port)
				}
			}
		}
		return nil
	}
}

func (w *wizard) showPairing() {
	w.say("")
	w.say("Pair the OffPing Gateway app: on the gateway phone open the app, then point the phone's camera")
	w.say("at this code, copy the text it shows and paste it in the app (or type the line below it).")
	if f, ok := w.Out.(*os.File); ok && isTerminal(f) {
		qrterm.Write(w.Out, w.pairing)
	}
	w.say("  %s", w.pairing)
	w.say("Keep it private: it works like a password. `offping pair` makes a new one if it ever leaks.")
}

func (w *wizard) gateway() error {
	w.say("   SMS Gateway for Android")
	w.say("   On the spare Android phone, open SMS Gateway for Android, turn on Local Server and tap Start.")
	w.say("   Its screen shows the address, username and password. A Tailscale address (100.x.y.z) works")
	w.say("   from anywhere; a Wi-Fi address (192.168.x.y) only while both are on the same Wi-Fi.")
	for {
		address, err := w.ask("   Gateway address", w.values["GATEWAY_URL"])
		if err != nil {
			return err
		}
		address = NormalizeGatewayURL(address)
		if !bridge.ValidBaseURL(address) {
			w.say("   That doesn't look like an address, e.g. 100.64.0.2 or http://192.168.1.50:8080")
			continue
		}
		user, err := w.ask("   Gateway username", firstNonEmpty(w.values["GATEWAY_USER"], "sms"))
		if err != nil {
			return err
		}
		pass, err := w.askSecret("   Gateway password", w.values["GATEWAY_PASS"])
		if err != nil {
			return err
		}
		w.set("GATEWAY_URL", address)
		w.set("GATEWAY_USER", user)
		w.set("GATEWAY_PASS", pass)
		problem, _ := bridge.CheckGatewayURL(w.ctx, address, user, pass)
		if problem == "" {
			w.say("   OK: the gateway's inbox is reachable.")
			break
		}
		if strings.Contains(problem, "HTTP 401") {
			problem = "wrong username or password"
		}
		w.say("   Problem: %s.", problem)
		again, err := w.yes("   Try again?", true)
		if err != nil {
			return err
		}
		if !again {
			w.say("   Keeping these settings. `offping check` tests them again later.")
			break
		}
	}
	if len(w.values["GATEWAY_PASS"]) < 16 {
		w.say("   Tip: a long random gateway password (16+ characters) is the main protection on mobile data.")
	}
	fallback, err := w.ask("   Optional second address for the same phone (home Wi-Fi), Enter to skip",
		w.values["GATEWAY_FALLBACK_URL"])
	if err != nil {
		return err
	}
	if fallback = NormalizeGatewayURL(fallback); fallback != "" {
		w.set("GATEWAY_FALLBACK_URL", fallback)
	}
	return nil
}

func (w *wizard) numbers() error {
	w.say("2. Who may use it")
	w.say("   Only these numbers get answers; texts from anyone else are ignored.")
	for {
		raw, err := w.ask("   Your phone number(s) with country code, comma separated", w.values["ALLOWED_NUMBERS"])
		if err != nil {
			return err
		}
		var numbers []string
		bad := ""
		for _, n := range strings.Split(raw, ",") {
			n = strings.ReplaceAll(strings.TrimSpace(n), " ", "")
			if n == "" {
				continue
			}
			if !bridge.PhonePattern.MatchString(n) {
				bad = n
			}
			numbers = append(numbers, n)
		}
		if len(numbers) == 0 || bad != "" {
			w.say("   Use the international format, e.g. +919876543210.")
			continue
		}
		w.set("ALLOWED_NUMBERS", strings.Join(numbers, ","))
		break
	}
	w.say("   Optional PIN: SMS sender numbers can be faked; with a PIN you text `AI <PIN> question`.")
	pin, err := w.ask("   PIN (Enter for none)", w.values["SMS_PIN"])
	if err != nil {
		return err
	}
	if pin != "" {
		w.set("SMS_PIN", pin)
	}
	return nil
}

func (w *wizard) ollama() error {
	w.say("3. Local AI (the AI trigger)")
	url := firstNonEmpty(w.values["OLLAMA_URL"], "http://localhost:11434")
	model, err := w.ask("   Model", firstNonEmpty(w.values["OLLAMA_MODEL"], DefaultModel))
	if err != nil {
		return err
	}
	w.set("OLLAMA_MODEL", model)
	names, problem := bridge.OllamaModels(w.ctx, url)
	if problem != "" {
		w.say("   Ollama isn't running at %s. Install it from https://ollama.com/download, then run:", url)
		w.say("   ollama pull %s", model)
		return nil
	}
	if bridge.ModelInstalled(model, names) {
		w.say("   OK: %s is installed.", model)
		return nil
	}
	pull, err := w.yes(fmt.Sprintf("   %s isn't downloaded yet (a few GB). Download it now?", model), true)
	if err != nil || !pull {
		return err
	}
	if err := w.Run("ollama", "pull", model); err != nil {
		w.say("   The download failed (%v). Run `ollama pull %s` later.", err, model)
	}
	return nil
}

func (w *wizard) claude() error {
	w.say("4. Claude (the AIPRO trigger, optional)")
	switch problem := bridge.CheckClaude(w.ctx, firstNonEmpty(w.values["CLAUDE_BIN"], "claude")); problem {
	case "":
		w.say("   OK: Claude Code is installed and signed in; AIPRO uses your own Claude plan.")
	case "CLI is missing":
		w.say("   Not installed. AIPRO is optional: install Claude Code and sign in to use your own Claude plan.")
	default:
		w.say("   Claude Code is installed but: %s. Run `claude` once and sign in to use AIPRO.", problem)
	}
	return nil
}

func (w *wizard) alerts() error {
	w.say("5. Alerts (optional)")
	w.say("   Get a phone notification when the gateway phone stops answering, through the free ntfy app.")
	topic := w.values["NTFY_TOPIC"]
	want, err := w.yes("   Turn on alerts?", topic != "")
	if err != nil {
		return err
	}
	if !want {
		w.set("NTFY_TOPIC", "")
		return nil
	}
	if topic == "" {
		random := make([]byte, 24)
		if _, err := rand.Read(random); err != nil {
			return err
		}
		topic = "offping-" + base64.RawURLEncoding.EncodeToString(random)
	}
	w.set("NTFY_TOPIC", topic)
	w.say("   In the ntfy app, subscribe to this topic on ntfy.sh (keep it private, it's the only key):")
	w.say("   %s", topic)
	return nil
}

// envQuote writes a value bash can source and ParseEnvFile reads back.
func envQuote(v string) string {
	if v != "" && strings.IndexFunc(v, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("+-_.:/,@%", r))
	}) < 0 {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

func (w *wizard) write(path string, previous []byte) error {
	if err := os.MkdirAll(w.Dir, 0o700); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# OffPing settings, written by `offping setup`. Private: contains the gateway password.\n")
	for _, key := range w.order {
		if v := w.values[key]; v != "" {
			fmt.Fprintf(&b, "export %s=%s\n", key, envQuote(v))
		}
	}
	if len(previous) > 0 && string(previous) != b.String() {
		if err := os.WriteFile(path+".bak", previous, 0o600); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	w.say("Settings saved to %s (readable only by you).", path)
	return nil
}

func (w *wizard) copyBinary() error {
	target := filepath.Join(w.Dir, "offping")
	if w.Exe == "" || sameFile(w.Exe, target) {
		return nil
	}
	data, err := os.ReadFile(w.Exe)
	if err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return err
	}
	w.say("Program copied to %s.", target)
	return nil
}

func sameFile(a, b string) bool {
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ia, ib)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
