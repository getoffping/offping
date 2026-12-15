// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package sleeper

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReasonToStayAwake(t *testing.T) {
	dir := t.TempDir()
	ssh := false
	c := &Config{Dir: dir, Idle: 300 * time.Second, WakeGrace: 60 * time.Second, SSHSessions: func() bool { return ssh }}
	now := time.Now()
	touch := func(name string, at time.Time) {
		path := filepath.Join(dir, name)
		os.WriteFile(path, nil, 0o644)
		os.Chtimes(path, at, at)
	}
	wokeLongAgo := now.Add(-time.Hour)

	touch(".last_poll", now)
	if r := c.ReasonToStayAwake(now, wokeLongAgo); r != "" {
		t.Fatalf("quiet server should sleep, got %q", r)
	}
	touch(".last_activity", now.Add(-100*time.Second))
	if r := c.ReasonToStayAwake(now, wokeLongAgo); r != "text answered 100s ago" {
		t.Fatalf("recent answer: %q", r)
	}
	touch(".last_activity", now.Add(-time.Hour))
	if r := c.ReasonToStayAwake(now, now.Add(-10*time.Second)); r != "" {
		t.Fatalf("bridge polled after waking: %q", r)
	}
	touch(".last_poll", now.Add(-time.Hour))
	if r := c.ReasonToStayAwake(now, now.Add(-10*time.Second)); r != "waiting for the bridge's first inbox check since waking" {
		t.Fatalf("grace: %q", r)
	}
	ssh = true
	if r := c.ReasonToStayAwake(now, wokeLongAgo); r != "SSH session open" {
		t.Fatalf("ssh: %q", r)
	}
	touch(".busy", now)
	if r := c.ReasonToStayAwake(now, wokeLongAgo); r != "bridge is answering a text" {
		t.Fatalf("busy: %q", r)
	}
	touch(".stay_awake", now)
	if r := c.ReasonToStayAwake(now, wokeLongAgo); r != ".stay_awake file present" {
		t.Fatalf("stay awake: %q", r)
	}
}
