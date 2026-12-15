// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package setup

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
)

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// readHidden reads one line with echo off (via stty, so no extra library is needed).
func readHidden(in *bufio.Reader) (string, error) {
	stty := func(arg string) {
		cmd := exec.Command("stty", arg)
		cmd.Stdin = os.Stdin
		_ = cmd.Run()
	}
	stty("-echo")
	defer stty("echo")
	text, err := in.ReadString('\n')
	return strings.TrimSpace(text), err
}
