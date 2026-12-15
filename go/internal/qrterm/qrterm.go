// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

// Package qrterm draws a QR code in a terminal, so a phone camera can copy a long line (the pairing line)
// instead of someone typing it. Each character cell holds two QR rows (the upper half block "▀" with
// separate foreground and background colours), and colours are explicit black on white, so the code
// scans the same in light and dark terminals.
package qrterm

import (
	"fmt"
	"io"
	"strings"

	"rsc.io/qr"
)

const quiet = 2 // modules of white border; scanners need some

// Write draws text as a QR code. Error correction M keeps it readable from a screen at an angle.
func Write(w io.Writer, text string) error {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return err
	}
	black := func(x, y int) bool {
		x, y = x-quiet, y-quiet
		return x >= 0 && y >= 0 && x < code.Size && y < code.Size && code.Black(x, y)
	}
	size := code.Size + 2*quiet
	var b strings.Builder
	for y := 0; y < size; y += 2 {
		b.WriteString("  ")
		for x := 0; x < size; x++ {
			fg, bg := 97, 107 // bright white text / background
			if black(x, y) {
				fg = 30
			}
			if black(x, y+1) {
				bg = 40
			}
			fmt.Fprintf(&b, "\x1b[%d;%dm▀", fg, bg)
		}
		b.WriteString("\x1b[0m\n")
	}
	_, err = io.WriteString(w, b.String())
	return err
}

// Modules reports the QR code's size in modules (for tests and for deciding whether it fits).
func Modules(text string) (int, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return 0, err
	}
	return code.Size, nil
}
