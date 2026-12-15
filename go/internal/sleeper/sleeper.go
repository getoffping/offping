// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

// Package sleeper is the Go port of sleeper.py: it deep-sleeps the server when SMS traffic is
// quiet and wakes it on an RTC timer to check for new texts. It runs as root and cooperates
// with the bridge through signal files in the bridge folder:
//
//	.last_activity  touched when a text is answered
//	.last_poll      touched after every successful inbox check
//	.busy           exists while a text is being answered
//	.stay_awake     owner's switch: never sleep while it exists
package sleeper

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config mirrors sleeper.py's environment variables.
type Config struct {
	Dir         string        // BRIDGE_DIR
	Idle        time.Duration // IDLE_SECONDS: stay awake this long after an answer
	WakeEvery   time.Duration // WAKE_EVERY: RTC alarm while asleep
	WakeGrace   time.Duration // WAKE_GRACE: wait for the bridge's first poll after waking
	DryRun      bool          // DRY_RUN=1: print instead of sleeping, then exit
	CheckEvery  time.Duration
	SSHSessions func() bool
	Suspend     func(seconds int) error
	Now         func() time.Time
}

func seconds(name string, def int) (time.Duration, error) {
	v := def
	if raw := os.Getenv(name); raw != "" {
		var err error
		if v, err = strconv.Atoi(strings.TrimSpace(raw)); err != nil {
			return 0, fmt.Errorf("%s must be an integer", name)
		}
	}
	return time.Duration(v) * time.Second, nil
}

// LoadConfig reads the same environment as sleeper.py.
func LoadConfig() (*Config, error) {
	c := &Config{Dir: os.Getenv("BRIDGE_DIR"), DryRun: os.Getenv("DRY_RUN") == "1", CheckEvery: 5 * time.Second,
		SSHSessions: sshSessions, Suspend: rtcwake, Now: time.Now}
	if c.Dir == "" {
		return nil, fmt.Errorf("BRIDGE_DIR must name the OffPing folder (offping install-sleeper sets it)")
	}
	var err error
	if c.Idle, err = seconds("IDLE_SECONDS", 300); err != nil {
		return nil, err
	}
	if c.WakeEvery, err = seconds("WAKE_EVERY", 120); err != nil {
		return nil, err
	}
	if c.WakeGrace, err = seconds("WAKE_GRACE", 60); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) mtime(name string) time.Time {
	info, err := os.Stat(filepath.Join(c.Dir, name))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func (c *Config) exists(name string) bool {
	_, err := os.Stat(filepath.Join(c.Dir, name))
	return err == nil
}

// sshSessions is true if anyone is logged in over SSH (keeps the machine up while it's administered).
func sshSessions() bool {
	out, err := exec.Command("loginctl", "list-sessions", "--no-legend").Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		props, _ := exec.Command("loginctl", "show-session", fields[0], "-p", "Service", "-p", "State").Output()
		if strings.Contains(string(props), "Service=sshd") && strings.Contains(string(props), "State=active") {
			return true
		}
	}
	return false
}

func rtcwake(seconds int) error {
	cmd := exec.Command("rtcwake", "-m", "mem", "-s", strconv.Itoa(seconds))
	return cmd.Run()
}

// ReasonToStayAwake is "" when the server may sleep now.
func (c *Config) ReasonToStayAwake(now, wokeAt time.Time) string {
	switch {
	case c.exists(".stay_awake"):
		return ".stay_awake file present"
	case c.exists(".busy"):
		return "bridge is answering a text"
	case now.Sub(c.mtime(".last_activity")) < c.Idle:
		return fmt.Sprintf("text answered %ds ago", int(now.Sub(c.mtime(".last_activity")).Seconds()))
	case c.mtime(".last_poll").Before(wokeAt) && now.Sub(wokeAt) < c.WakeGrace:
		return "waiting for the bridge's first inbox check since waking"
	case c.SSHSessions():
		return "SSH session open"
	}
	return ""
}

// Run loops forever (or once with DryRun).
func Run(c *Config, logger *log.Logger) {
	dry := ""
	if c.DryRun {
		dry = " (DRY RUN)"
	}
	logger.Printf("sleeper: idle %ds, wake every %ds, grace %ds, dir %s%s",
		int(c.Idle.Seconds()), int(c.WakeEvery.Seconds()), int(c.WakeGrace.Seconds()), c.Dir, dry)
	wokeAt := c.Now()
	lastReason := ""
	for {
		reason := c.ReasonToStayAwake(c.Now(), wokeAt)
		if reason == "" {
			logger.Printf("quiet: sleeping, RTC wake in %ds", int(c.WakeEvery.Seconds()))
			if !c.DryRun {
				if err := c.Suspend(int(c.WakeEvery.Seconds())); err != nil {
					logger.Printf("rtcwake failed: %v", err)
				}
			}
			wokeAt = c.Now()
			logger.Printf("woke")
			lastReason = ""
			if c.DryRun {
				return
			}
		} else if reason != lastReason && !strings.HasPrefix(reason, "text answered") {
			logger.Printf("awake: %s", reason)
			lastReason = reason
		}
		time.Sleep(c.CheckEvery)
	}
}
