// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

// Package rootsetup holds the two one-time, root-only steps on a Linux server, run as
// `sudo offping install-sleeper` and `sudo offping harden`. They replace install_sleeper.sh and harden_lenovo.sh.
// Every file path is under Host.Root and every system command goes through Host.Run, so tests can run them safely.
package rootsetup

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Host is the machine being changed.
type Host struct {
	Root      string // "/" for real; a temporary folder in tests
	BridgeDir string // the folder with offping, .env and the signal files (the user's install folder)
	User      string // the account that runs OffPing (from SUDO_USER)
	UserHome  string
	Exe       string // the running offping binary
	Out       io.Writer
	Run       func(name string, args ...string) error
	Output    func(name string, args ...string) (string, error)
	Exists    func(name string) bool // is a program installed (e.g. ufw, tailscale)
}

// Real describes this machine; it must run as root through sudo.
func Real(bridgeDir string) (*Host, error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("run this with sudo, e.g.  sudo ./offping install-sleeper")
	}
	user := os.Getenv("SUDO_USER")
	if user == "" || user == "root" {
		return nil, errors.New("run it with sudo from your own account (not as root directly), so OffPing knows your user")
	}
	home := filepath.Join("/home", user)
	if out, err := exec.Command("getent", "passwd", user).Output(); err == nil {
		if fields := strings.Split(strings.TrimSpace(string(out)), ":"); len(fields) >= 6 {
			home = fields[5]
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return &Host{Root: "/", BridgeDir: bridgeDir, User: user, UserHome: home, Exe: exe, Out: os.Stdout,
		Run: func(name string, args ...string) error {
			cmd := exec.Command(name, args...)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			return cmd.Run()
		},
		Output: func(name string, args ...string) (string, error) {
			out, err := exec.Command(name, args...).CombinedOutput()
			return string(out), err
		},
		Exists: func(name string) bool { _, err := exec.LookPath(name); return err == nil },
	}, nil
}

func (h *Host) path(p string) string { return filepath.Join(h.Root, p) }

func (h *Host) say(format string, args ...any) { fmt.Fprintf(h.Out, format+"\n", args...) }

func (h *Host) write(p, content string, mode os.FileMode) error {
	full := h.path(p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(full, []byte(content), mode); err != nil {
		return err
	}
	return os.Chmod(full, mode)
}

const (
	sleeperDir   = "/usr/local/lib/offping"
	sleeperUnit  = "/etc/systemd/system/offping-sleeper.service"
	lidConf      = "/etc/systemd/logind.conf.d/10-lid-ignore.conf"
	oldUnit      = "/etc/systemd/system/sms-sleeper.service"
	oldDir       = "/usr/local/lib/sms-sleeper"
	keepAwakeCfg = "/etc/systemd/logind.conf.d/10-server.conf"
)

// SleeperUnit is the root service: a root-owned copy of offping runs `offping sleeper`.
func SleeperUnit(bridgeDir string) string {
	return fmt.Sprintf(`[Unit]
Description=OffPing: sleep when no SMS traffic, wake on a timer to check for texts
After=network-online.target

[Service]
Environment=BRIDGE_DIR=%s
Environment=IDLE_SECONDS=300
Environment=WAKE_EVERY=120
Environment=WAKE_GRACE=60
ExecStart=%s/offping sleeper
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
`, bridgeDir, sleeperDir)
}

// InstallSleeper sets up (or with undo, removes) the sleep-when-quiet service.
func InstallSleeper(h *Host, undo bool) error {
	if undo {
		_ = h.Run("systemctl", "disable", "--now", "offping-sleeper")
		for _, p := range []string{sleeperUnit, lidConf} {
			os.Remove(h.path(p))
		}
		os.RemoveAll(h.path(sleeperDir))
		_ = h.Run("systemctl", "daemon-reload")
		_ = h.Run("systemctl", "kill", "-s", "HUP", "systemd-logind")
		h.say("Sleeper removed; the server stays awake again.")
		return nil
	}
	h.say("==> Root-owned copy of offping (root never runs code from a folder your account can change)")
	data, err := os.ReadFile(h.Exe)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.path(sleeperDir), 0o755); err != nil {
		return err
	}
	if err := h.write(sleeperDir+"/offping", string(data), 0o755); err != nil {
		return err
	}
	h.say("==> Lid close does nothing (a lid-triggered sleep would have no wake alarm)")
	if err := h.write(lidConf, "[Login]\nHandleLidSwitch=ignore\nHandleLidSwitchExternalPower=ignore\nHandleLidSwitchDocked=ignore\n", 0o644); err != nil {
		return err
	}
	_ = h.Run("systemctl", "kill", "-s", "HUP", "systemd-logind")
	h.say("==> Undo the old keep-awake settings, if any (they block sleep)")
	os.Remove(h.path(keepAwakeCfg))
	_ = h.Run("systemctl", "unmask", "sleep.target", "suspend.target", "hibernate.target", "hybrid-sleep.target",
		"suspend-then-hibernate.target")
	if _, err := os.Stat(h.path(oldUnit)); err == nil {
		h.say("==> Replace the older Python sleeper (sms-sleeper)")
		_ = h.Run("systemctl", "disable", "--now", "sms-sleeper")
		os.Remove(h.path(oldUnit))
		os.RemoveAll(h.path(oldDir))
	}
	h.say("==> Service offping-sleeper")
	if err := h.write(sleeperUnit, SleeperUnit(h.BridgeDir), 0o644); err != nil {
		return err
	}
	if err := h.Run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := h.Run("systemctl", "enable", "--now", "offping-sleeper"); err != nil {
		return err
	}
	h.say("Installed. Keep the server awake: touch %s/.stay_awake (remove it to resume sleeping).", h.BridgeDir)
	h.say("It also stays awake while an SSH session is open. Undo: sudo ./offping install-sleeper --undo")
	return nil
}

// HardenOptions come from flags; zero values are filled in from the machine.
type HardenOptions struct {
	LAN         string // home network, e.g. 192.168.1.0/24
	SSHPort     string
	PhoneListen string // companion mode's PHONE_LISTEN, if any
}

// SSHHardening is the sshd drop-in: keys only, no root, one user, fewer attempts.
func SSHHardening(user string) string {
	return "PasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin no\nAllowUsers " + user +
		"\nMaxAuthTries 3\nLoginGraceTime 30\nX11Forwarding no\nAllowAgentForwarding no\n"
}

// Harden applies the server hardening (safe to re-run). See docs/SECURITY.md.
func Harden(h *Host, o HardenOptions) error {
	if o.SSHPort == "" {
		if out, err := h.Output("sshd", "-T", "-C", "user=root,host=localhost,addr=127.0.0.1"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				if f := strings.Fields(line); len(f) == 2 && f[0] == "port" {
					o.SSHPort = f[1]
					break
				}
			}
		}
		if o.SSHPort == "" {
			o.SSHPort = "22" // keep the port sshd really uses, so the firewall never locks you out
		}
	}
	if o.LAN == "" {
		return errors.New("could not tell the home network: pass --lan, e.g. --lan 192.168.1.0/24")
	}
	if _, _, err := net.ParseCIDR(o.LAN); err != nil {
		return fmt.Errorf("--lan %q is not a network like 192.168.1.0/24", o.LAN)
	}
	h.say("    SSH port %s, home network %s", o.SSHPort, o.LAN)

	h.say("==> 1. SSH: keys only, no root, only user %s, fewer login attempts", h.User)
	keys, _ := os.ReadFile(h.path(filepath.Join(h.UserHome, ".ssh/authorized_keys")))
	if len(strings.TrimSpace(string(keys))) == 0 {
		return errors.New("~/.ssh/authorized_keys is empty: refusing to turn off passwords (you would be locked out)")
	}
	conf := "/etc/ssh/sshd_config.d/20-hardening.conf"
	if err := h.write(conf, SSHHardening(h.User), 0o644); err != nil {
		return err
	}
	if out, err := h.Output("sshd", "-t"); err != nil {
		os.Remove(h.path(conf))
		return fmt.Errorf("sshd rejected the settings, so nothing was changed: %s", strings.TrimSpace(out))
	}
	if err := h.write("/etc/ssh/sshd_config.d/10-port.conf", "Port "+o.SSHPort+"\n", 0o644); err != nil {
		return err
	}
	if err := h.Run("systemctl", "reload", "sshd"); err != nil {
		return err
	}

	h.say("==> 2. Firewall: deny incoming; SSH, LocalSend and the OffPing app only from the home network")
	if !h.Exists("ufw") {
		h.say("    ufw is not installed: skipped (install it and run harden again)")
	} else {
		steps := [][]string{{"default", "deny", "incoming"}, {"default", "allow", "outgoing"}}
		for _, proto := range []string{"tcp", "udp"} {
			_ = h.Run("ufw", "delete", "allow", "53317/"+proto) // Omarchy's LocalSend default: open to any network
		}
		steps = append(steps,
			[]string{"allow", "from", o.LAN, "to", "any", "port", "53317", "proto", "tcp"},
			[]string{"allow", "from", o.LAN, "to", "any", "port", "53317", "proto", "udp"},
			[]string{"allow", "from", o.LAN, "to", "any", "port", o.SSHPort, "proto", "tcp"})
		_, lan, _ := net.ParseCIDR(o.LAN)
		for _, address := range strings.Split(o.PhoneListen, ",") {
			host, port, err := net.SplitHostPort(strings.TrimSpace(address))
			if err != nil {
				continue
			}
			switch ip := net.ParseIP(host); {
			case ip != nil && lan.Contains(ip):
				steps = append(steps, []string{"allow", "from", o.LAN, "to", "any", "port", port, "proto", "tcp",
					"comment", "OffPing companion app"})
			case tailnetIP(ip):
				steps = append(steps, []string{"allow", "in", "on", "tailscale0", "to", "any", "port", port, "proto",
					"tcp", "comment", "OffPing companion app over Tailscale"})
			}
		}
		steps = append(steps, []string{"logging", "low"}, []string{"--force", "enable"})
		for _, s := range steps {
			if err := h.Run("ufw", s...); err != nil {
				return fmt.Errorf("ufw %s: %w", strings.Join(s, " "), err)
			}
		}
	}

	h.say("==> 3. Tailscale: accept no incoming tailnet connections")
	phoneOnTailnet := false
	for _, address := range strings.Split(o.PhoneListen, ",") {
		if host, _, err := net.SplitHostPort(strings.TrimSpace(address)); err == nil && tailnetIP(net.ParseIP(host)) {
			phoneOnTailnet = true
		}
	}
	switch {
	case !h.Exists("tailscale"):
		h.say("    tailscale not installed: skipped")
	case phoneOnTailnet:
		h.say("    skipped: the OffPing app connects to this server over Tailscale (shields-up would block it)")
	default:
		if err := h.Run("tailscale", "set", "--shields-up"); err != nil {
			return err
		}
	}

	h.say("==> 4. OffPing files: only %s can read them", h.User)
	os.Chmod(h.path(h.BridgeDir), 0o700)
	for _, f := range []string{".env", "conversations.json", "answer_cache.json", "companion.json"} {
		os.Chmod(h.path(filepath.Join(h.BridgeDir, f)), 0o600)
	}

	h.say("==> 5. Journal: keep logs (they contain your questions) at most 2 weeks")
	if err := h.write("/etc/systemd/journald.conf.d/retention.conf", "[Journal]\nMaxRetentionSec=2week\n", 0o644); err != nil {
		return err
	}
	if err := h.Run("systemctl", "restart", "systemd-journald"); err != nil {
		return err
	}
	h.say("Done. Re-run any time; see docs/SECURITY.md for what each step does.")
	return nil
}

// HomeLAN guesses the home network from this machine's private IPv4 address (as a /24).
func HomeLAN() string {
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok {
				if ip := ipnet.IP.To4(); ip != nil && ip.IsPrivate() {
					return fmt.Sprintf("%d.%d.%d.0/24", ip[0], ip[1], ip[2])
				}
			}
		}
	}
	return ""
}

// tailnetIP reports a Tailscale address (100.64.0.0/10).
func tailnetIP(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 100 && ip4[1]&0xc0 == 64
}
