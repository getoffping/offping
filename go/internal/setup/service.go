// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func goos() string { return runtime.GOOS }

// SystemdUnit is the user service: it starts at boot (with linger) and restarts on failure.
func SystemdUnit(dir, path string) string {
	return fmt.Sprintf(`[Unit]
Description=OffPing SMS bridge
After=network-online.target
# Never alongside the older Python bridge: two bridges send double replies.
Conflicts=sms-bridge.service

[Service]
WorkingDirectory=%[1]s
Environment=PATH=%[2]s
ExecStart=%[1]s/offping run
Restart=always
RestartSec=10

[Install]
WantedBy=default.target
`, dir, path)
}

// LaunchdPlist is the macOS login agent; logs go to a rotating file in the install folder.
func LaunchdPlist(dir, path string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%[3]s</string>
  <key>ProgramArguments</key>
  <array><string>%[1]s/offping</string><string>run</string><string>--log-file</string><string>%[1]s/offping.log</string></array>
  <key>WorkingDirectory</key><string>%[1]s</string>
  <key>EnvironmentVariables</key><dict><key>PATH</key><string>%[2]s</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
</dict>
</plist>
`, xmlEscape(dir), xmlEscape(path), LaunchdLabel)
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// ServiceFile is where the service definition goes on this system.
func ServiceFile(goos, home string) string {
	if goos == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", LaunchdLabel+".plist")
	}
	return filepath.Join(home, ".config", "systemd", "user", ServiceName+".service")
}

func (w *wizard) service() error {
	w.say("")
	w.say("6. Run in the background")
	if w.GOOS != "linux" && w.GOOS != "darwin" {
		w.say("   No background service for %s yet; start it with: %s run", w.GOOS, filepath.Join(w.Dir, "offping"))
		return nil
	}
	w.say("   Only ONE computer may run OffPing for a gateway phone; two would send every reply twice.")
	start, err := w.yes("   Start OffPing now and at every boot?", true)
	if err != nil || !start {
		if err == nil {
			w.say("   Not started. Start it by hand with: %s run", filepath.Join(w.Dir, "offping"))
		}
		return err
	}
	file := ServiceFile(w.GOOS, w.Home)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	path := os.Getenv("PATH") // where claude, codex and ollama are found right now
	content := SystemdUnit(w.Dir, path)
	if w.GOOS == "darwin" {
		content = LaunchdPlist(w.Dir, path)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		return err
	}
	w.say("   Service file: %s", file)
	if w.GOOS == "darwin" {
		target := fmt.Sprintf("gui/%d", w.UID)
		_ = w.Run("launchctl", "bootout", target+"/"+LaunchdLabel) // fine if it wasn't loaded
		if err := w.Run("launchctl", "bootstrap", target, file); err != nil {
			return fmt.Errorf("launchctl could not start OffPing: %w", err)
		}
		w.say("   Running. Logs: %s/offping.log", w.Dir)
		return nil
	}
	if err := w.Run("systemctl", "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl could not reload: %w", err)
	}
	if err := w.Run("systemctl", "--user", "enable", "--now", ServiceName); err != nil {
		return fmt.Errorf("systemctl could not start OffPing: %w", err)
	}
	w.say("   Running.")
	if out, err := w.Output("loginctl", "show-user", w.User, "--property=Linger"); err == nil &&
		!strings.Contains(out, "Linger=yes") {
		w.say("   To keep it running while you're logged out and after reboots, run this once (needs your password):")
		w.say("   sudo loginctl enable-linger %s", w.User)
	}
	return nil
}
