// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/getoffping/offping/go/internal/bridge"
	"github.com/getoffping/offping/go/internal/setup"
)

// ago prints how long ago a signal file was touched ("never" if it doesn't exist).
func ago(path string, now time.Time) (string, time.Duration) {
	info, err := os.Stat(path)
	if err != nil {
		return "never", -1
	}
	d := now.Sub(info.ModTime())
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s ago", int(d.Seconds())), d
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes())), d
	case d < 48*time.Hour:
		return fmt.Sprintf("%.1f h ago", d.Hours()), d
	}
	return fmt.Sprintf("%d days ago (%s)", int(d.Hours()/24), info.ModTime().Format("2 Jan 15:04")), d
}

// serviceState asks systemd or launchd whether the background service runs.
func serviceState(runCmd func(string, ...string) (string, error)) string {
	if runtime.GOOS == "darwin" {
		out, err := runCmd("launchctl", "print", fmt.Sprintf("gui/%d/%s", os.Getuid(), setup.LaunchdLabel))
		switch {
		case err != nil:
			return "not installed (run `offping setup`)"
		case strings.Contains(out, "state = running"):
			return "running (launchd agent " + setup.LaunchdLabel + ")"
		}
		return "installed, not running"
	}
	out, _ := runCmd("systemctl", "--user", "is-active", setup.ServiceName)
	state := strings.TrimSpace(out)
	if state == "active" {
		return "running (systemd user service " + setup.ServiceName + ")"
	}
	if py, _ := runCmd("systemctl", "--user", "is-active", "sms-bridge"); strings.TrimSpace(py) == "active" {
		return "not running; the older Python bridge (sms-bridge) is running instead"
	}
	if state == "" {
		state = "unknown"
	}
	return state + " (start: systemctl --user start " + setup.ServiceName + ")"
}

func status(out io.Writer, runCmd func(string, ...string) (string, error)) int {
	file := bridge.SettingsFile()
	if _, err := os.Stat(file); err != nil && os.Getenv("GATEWAY_URL") == "" {
		fmt.Fprintf(out, "No settings at %s. Run `offping setup` first.\n", file)
		return 1
	}
	cfg := bridge.LoadConfig(bridge.FileOrEnv(file))
	now := time.Now()
	pin, alerts := "off", "off"
	if cfg.SMSPin != "" {
		pin = "on"
	}
	if cfg.NtfyTopic != "" {
		alerts = "on"
	}
	fmt.Fprintf(out, "Settings:         %s\n", file)
	phoneOK := true
	if cfg.Companion() {
		var contact string
		contact, phoneOK = bridge.PhoneContact(cfg, now)
		fmt.Fprintf(out, "Gateway:          companion app on %s, %s", strings.Join(cfg.PhoneAddresses(), " or "), contact)
	} else {
		fmt.Fprintf(out, "Gateway:          %s", cfg.GatewayURL)
		if cfg.GatewayFallbackURL != "" {
			fmt.Fprintf(out, " (fallback %s)", cfg.GatewayFallbackURL)
		}
	}
	fmt.Fprintf(out, "\nAllowed:          %d number(s), PIN %s, alerts %s, local model %s\n",
		len(cfg.Allowed), pin, alerts, cfg.OllamaModel)
	fmt.Fprintf(out, "Service:          %s\n", serviceState(runCmd))
	poll, since := ago(filepath.Join(cfg.MarkDir, ".last_poll"), now)
	fmt.Fprintf(out, "Last inbox check: %s\n", poll)
	answer, _ := ago(filepath.Join(cfg.MarkDir, ".last_activity"), now)
	fmt.Fprintf(out, "Last answer:      %s\n", answer)
	healthy := since >= 0 && since < 2*time.Minute && phoneOK
	if incident := bridge.LoadState(cfg.StateFile).Incident; incident != nil {
		started := time.Unix(int64(incident.Since), 0).Format("2 Jan 15:04")
		note := ""
		if incident.Alerted {
			note = ", alert sent"
		}
		fmt.Fprintf(out, "Gateway problem:  unreachable since %s%s\n", started, note)
		healthy = false
	}
	if !healthy {
		fmt.Fprintln(out, "Not healthy. Details: `offping check` and `offping logs`.")
		return 1
	}
	fmt.Fprintln(out, "Healthy.")
	return 0
}

func logs(out, errOut io.Writer, lines int, follow bool) int {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		file := filepath.Join(bridge.HomeDir(), "offping.log")
		args := []string{"-n", fmt.Sprint(lines)}
		if follow {
			args = append(args, "-f")
		}
		cmd = exec.Command("tail", append(args, file)...)
	} else {
		args := []string{"--user", "-u", setup.ServiceName, "-n", fmt.Sprint(lines), "--no-pager", "-o", "short-iso"}
		if follow {
			args = append(args, "-f")
		}
		cmd = exec.Command("journalctl", args...)
	}
	cmd.Stdout, cmd.Stderr = out, errOut
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(errOut, "could not read the logs:", err)
		return 1
	}
	return 0
}
