// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package qrterm

import (
	"bytes"
	"strings"
	"testing"
)

func TestPairingLineFitsAScreen(t *testing.T) {
	line := "offping://192.168.100.200:8443#" + strings.Repeat("A", 43) + "." + strings.Repeat("B", 43)
	size, err := Modules(line)
	if err != nil {
		t.Fatal(err)
	}
	if size > 49 { // version 8 or less: about 25 terminal rows
		t.Fatalf("QR code is %d modules wide; too big for a terminal", size)
	}
	var out bytes.Buffer
	if err := Write(&out, line); err != nil {
		t.Fatal(err)
	}
	rows := strings.Count(out.String(), "\n")
	if rows != (size+2*quiet+1)/2 {
		t.Fatalf("%d rows for %d modules", rows, size)
	}
	if !strings.Contains(out.String(), "\x1b[30;") || !strings.HasSuffix(out.String(), "\x1b[0m\n") {
		t.Fatal("missing colours or reset")
	}
}
