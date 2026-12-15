// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package logfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatesKeepsBackupsAndStaysPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.log")
	l, err := Open(path, 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		l.Write([]byte(strings.Repeat("x", 39) + "\n"))
	}
	l.Close()
	for _, name := range []string{path, path + ".1", path + ".2"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
		if info.Size() > 100 || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: size %d mode %v", name, info.Size(), info.Mode().Perm())
		}
	}
	if _, err := os.Stat(path + ".3"); err == nil {
		t.Error("kept more than 2 backups")
	}
}
