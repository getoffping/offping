// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

// Command offping is OffPing in one binary: AI by SMS, no internet needed on your phone.
//
//	offping setup [--dir DIR] [--no-service]  guided first-time setup
//	offping [run] [--log-file FILE]          poll the gateway phone and answer texts (default)
//	offping check   (or --check)             check settings and services without sending SMS
//	offping status                           is it running, when did it last check the inbox
//	offping logs [-n N] [-f]                 recent log lines
//	offping pair [--address HOST:PORT]       pair the OffPing companion app (prints its pairing line)
//	sudo offping install-sleeper [--undo]    install the sleep-when-quiet root service (Linux)
//	sudo offping harden [--lan N] [--ssh-port P]  SSH keys only, firewall, journal retention (Linux)
//	offping sleeper                          deep-sleep the server between texts (runs as root)
//	offping version
//
// Settings come from the environment, then from the settings file: OFFPING_ENV, or .env next to the
// binary (the same variables as bridge.py; see docs/SETUP.md).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/getoffping/offping/go/internal/bridge"
	"github.com/getoffping/offping/go/internal/logfile"
	"github.com/getoffping/offping/go/internal/qrterm"
	"github.com/getoffping/offping/go/internal/rootsetup"
	"github.com/getoffping/offping/go/internal/setup"
	"github.com/getoffping/offping/go/internal/sleeper"
)

var version = "0.5.0-dev"

const usage = `usage: offping <command>

  setup      guided first-time setup (tests each step, writes settings, starts the service)
  run        poll the gateway phone and answer texts (the default)
  check      check settings and services without sending SMS (also: --check)
  status     is it running, when did it last check the inbox
  logs       recent log lines (-n N, -f to follow)
  pair       pair the OffPing companion app (--address HOST:PORT, --new-cert)
  install-sleeper   (sudo) install the sleep-when-quiet service; --undo removes it
  harden     (sudo) SSH keys only, home-network firewall, 2-week journal (--lan, --ssh-port)
  sleeper    deep-sleep the server between texts (runs as root)
  version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func loadConfig() *bridge.Config {
	return bridge.LoadConfig(bridge.FileOrEnv(bridge.SettingsFile()))
}

func commandOutput(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return string(out), err
}

func run(args []string, stdout, stderr io.Writer) int {
	command := "run"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		command, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("offping "+command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	var (
		check     *bool
		logFile   *string
		dir       *string
		noService *bool
		lines     *int
		follow    *bool
		address   *string
		newCert   *bool
		undo      *bool
		lan       *string
		sshPort   *string
	)
	switch command {
	case "run":
		check = flags.Bool("check", false, "check configured services without polling or sending SMS")
		logFile = flags.String("log-file", "", "write logs to a rotating file instead of standard output")
	case "setup":
		home, _ := os.UserHomeDir()
		dir = flags.String("dir", filepath.Join(home, "offping"), "install folder")
		noService = flags.Bool("no-service", false, "only write the settings; don't install or start the service")
	case "pair":
		address = flags.String("address", "", "host:port the app connects to (default: PHONE_LISTEN)")
		newCert = flags.Bool("new-cert", false, "also replace the server certificate")
	case "install-sleeper":
		undo = flags.Bool("undo", false, "remove the sleeper service")
	case "harden":
		lan = flags.String("lan", rootsetup.HomeLAN(), "home network allowed to reach SSH and the app")
		sshPort = flags.String("ssh-port", "", "SSH port (default: the one sshd uses now)")
	case "logs":
		lines = flags.Int("n", 50, "number of lines")
		follow = flags.Bool("f", false, "keep showing new lines")
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if command == "run" && *check {
		if *logFile != "" {
			fmt.Fprintln(stderr, "--check and --log-file can't be used together")
			return 2
		}
		command = "check"
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch command {
	case "version":
		fmt.Fprintln(stdout, "offping", version)
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "check":
		return bridge.New(loadConfig(), log.New(io.Discard, "", 0)).Check(ctx, stdout)
	case "status":
		return status(stdout, commandOutput)
	case "logs":
		return logs(stdout, stderr, *lines, *follow)
	case "pair":
		return pair(stdout, stderr, *address, *newCert)
	case "install-sleeper", "harden":
		host, err := rootsetup.Real(bridge.HomeDir())
		if err == nil && command == "install-sleeper" {
			err = rootsetup.InstallSleeper(host, *undo)
		} else if err == nil {
			err = rootsetup.Harden(host, rootsetup.HardenOptions{LAN: *lan, SSHPort: *sshPort,
				PhoneListen: loadConfig().PhoneListen})
		}
		if err != nil {
			fmt.Fprintln(stderr, command+":", err)
			return 1
		}
		return 0
	case "setup":
		target, err := filepath.Abs(*dir)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := setup.Run(ctx, setup.Defaults(target, !*noService)); err != nil {
			fmt.Fprintln(stderr, "setup stopped:", err)
			return 1
		}
		return 0
	case "sleeper":
		cfg, err := sleeper.LoadConfig()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		sleeper.Run(cfg, log.New(stdout, "", 0))
		return 0
	case "run":
		var out io.Writer = stdout
		if *logFile != "" {
			rotating, err := logfile.Open(*logFile, 1<<20, 3)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			defer rotating.Close()
			out = rotating
		}
		if err := bridge.New(loadConfig(), log.New(out, "", 0)).Run(ctx); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", command, usage)
		return 2
	}
}

func pair(out, errOut io.Writer, address string, newCert bool) int {
	cfg := loadConfig()
	if address == "" {
		address = cfg.PhoneListen
	}
	if address == "" {
		fmt.Fprintln(errOut, "Give the address the phone connects to, e.g. offping pair --address 100.64.0.1:8443")
		fmt.Fprintln(errOut, "(this computer's Tailscale address works from anywhere; its Wi-Fi address only at home)")
		return 2
	}
	line, err := bridge.Pair(cfg, address, newCert)
	if err != nil {
		fmt.Fprintln(errOut, "pairing failed:", err)
		return 1
	}
	fmt.Fprintln(out, "Pairing line for the OffPing app. Keep it private: it works like a password.")
	fmt.Fprintln(out, "")
	if f, ok := out.(*os.File); ok && isTerminal(f) {
		fmt.Fprintln(out, "Point the phone's camera at this code, copy the text it shows, and paste it in the app:")
		if err := qrterm.Write(out, line); err != nil {
			fmt.Fprintln(errOut, "(no QR code:", err, ")")
		}
		fmt.Fprintln(out, "")
		fmt.Fprintln(out, "Or copy the line:")
	}
	fmt.Fprintln(out, "  "+line)
	fmt.Fprintln(out, "")
	fmt.Fprintf(out, "Settings for %s (add them if they aren't there yet):\n", bridge.SettingsFile())
	fmt.Fprintln(out, "  export GATEWAY_MODE=companion")
	fmt.Fprintf(out, "  export PHONE_LISTEN=%s\n", address)
	fmt.Fprintln(out, "A running OffPing picks up this line by itself (restart it after --new-cert or a PHONE_LISTEN change).")
	fmt.Fprintln(out, "Pairing again replaces this line; the app must then pair again.")
	return 0
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
