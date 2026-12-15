// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package rootsetup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeHost struct {
	calls     []string
	sshdOK    bool
	installed map[string]bool
}

func newHost(t *testing.T, f *fakeHost) *Host {
	root := t.TempDir()
	exe := filepath.Join(t.TempDir(), "offping")
	os.WriteFile(exe, []byte("binary"), 0o755)
	h := &Host{Root: root, BridgeDir: "/home/alice/sms_llm", User: "alice", UserHome: "/home/alice", Exe: exe,
		Out: &bytes.Buffer{},
		Run: func(name string, args ...string) error {
			f.calls = append(f.calls, name+" "+strings.Join(args, " "))
			return nil
		},
		Output: func(name string, args ...string) (string, error) {
			f.calls = append(f.calls, name+" "+strings.Join(args, " "))
			if len(args) > 0 && args[0] == "-T" {
				return "port 2222\npasswordauthentication yes\n", nil
			}
			if f.sshdOK {
				return "", nil
			}
			return "bad option", errors.New("exit 255")
		},
		Exists: func(name string) bool { return f.installed[name] },
	}
	os.MkdirAll(filepath.Join(root, "/home/alice/sms_llm"), 0o755)
	return h
}

func read(t *testing.T, h *Host, p string) string {
	data, err := os.ReadFile(h.path(p))
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return string(data)
}

func TestInstallSleeperReplacesThePythonOne(t *testing.T) {
	f := &fakeHost{}
	h := newHost(t, f)
	h.write(oldUnit, "old", 0o644)
	h.write(keepAwakeCfg, "old", 0o644)
	if err := InstallSleeper(h, false); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(h.path(sleeperDir + "/offping")); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("root copy: %v", err)
	}
	unit := read(t, h, sleeperUnit)
	if !strings.Contains(unit, "ExecStart=/usr/local/lib/offping/offping sleeper") ||
		!strings.Contains(unit, "BRIDGE_DIR=/home/alice/sms_llm") {
		t.Fatalf("unit:\n%s", unit)
	}
	if !strings.Contains(read(t, h, lidConf), "HandleLidSwitch=ignore") {
		t.Fatal("lid setting missing")
	}
	for _, gone := range []string{oldUnit, keepAwakeCfg} {
		if _, err := os.Stat(h.path(gone)); err == nil {
			t.Errorf("%s still there", gone)
		}
	}
	calls := strings.Join(f.calls, "\n")
	for _, want := range []string{"systemctl disable --now sms-sleeper", "systemctl daemon-reload",
		"systemctl enable --now offping-sleeper"} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing %q in:\n%s", want, calls)
		}
	}
	if err := InstallSleeper(h, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.path(sleeperUnit)); err == nil {
		t.Error("undo left the unit")
	}
}

func TestHardenWritesSettingsAndOpensOnlyTheHomeNetwork(t *testing.T) {
	f := &fakeHost{sshdOK: true, installed: map[string]bool{"ufw": true, "tailscale": true}}
	h := newHost(t, f)
	h.write("/home/alice/.ssh/authorized_keys", "ssh-ed25519 AAAA test", 0o600)
	err := Harden(h, HardenOptions{LAN: "192.168.1.0/24", PhoneListen: "192.168.1.20:8443"})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, h, "/etc/ssh/sshd_config.d/20-hardening.conf"); !strings.Contains(got, "AllowUsers alice") ||
		!strings.Contains(got, "PasswordAuthentication no") {
		t.Fatalf("sshd: %s", got)
	}
	if read(t, h, "/etc/ssh/sshd_config.d/10-port.conf") != "Port 2222\n" {
		t.Fatal("kept SSH port wrong")
	}
	calls := strings.Join(f.calls, "\n")
	for _, want := range []string{"ufw allow from 192.168.1.0/24 to any port 2222 proto tcp",
		"ufw allow from 192.168.1.0/24 to any port 8443 proto tcp comment OffPing companion app",
		"ufw --force enable", "tailscale set --shields-up", "systemctl restart systemd-journald"} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing %q in:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "allow 8443") || strings.Contains(calls, "from any") {
		t.Errorf("opened something beyond the home network:\n%s", calls)
	}
}

func TestHardenSafetyChecks(t *testing.T) {
	f := &fakeHost{sshdOK: true, installed: map[string]bool{"ufw": true, "tailscale": true}}
	h := newHost(t, f)
	if err := Harden(h, HardenOptions{LAN: "192.168.1.0/24"}); err == nil || !strings.Contains(err.Error(), "authorized_keys") {
		t.Fatalf("no keys must stop it: %v", err)
	}
	h.write("/home/alice/.ssh/authorized_keys", "ssh-ed25519 AAAA test", 0o600)
	f.sshdOK = false
	if err := Harden(h, HardenOptions{LAN: "192.168.1.0/24"}); err == nil {
		t.Fatal("an sshd config error must stop it")
	}
	if _, err := os.Stat(h.path("/etc/ssh/sshd_config.d/20-hardening.conf")); err == nil {
		t.Fatal("a rejected sshd config must be removed")
	}
	f.sshdOK = true
	f.calls = nil
	if err := Harden(h, HardenOptions{LAN: "192.168.1.0/24", PhoneListen: "192.168.1.20:8443, 100.64.0.7:8443"}); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(f.calls, "\n")
	if strings.Contains(calls, "shields-up") {
		t.Fatal("shields-up would block an app that connects over Tailscale")
	}
	for _, want := range []string{
		"ufw allow from 192.168.1.0/24 to any port 8443 proto tcp comment OffPing companion app",
		"ufw allow in on tailscale0 to any port 8443 proto tcp comment OffPing companion app over Tailscale",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing %q in:\n%s", want, calls)
		}
	}
	if err := Harden(h, HardenOptions{LAN: "not-a-network"}); err == nil {
		t.Fatal("a bad --lan must be refused")
	}
}
