// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Triggers in the order bridge.py lists its backends.
var Triggers = []string{"ai", "aipro", "gpt"}

// Backend answers one question with the conversation so far.
type Backend func(ctx context.Context, question string, history [][2]string) (string, error)

var errEmptyAnswer = errors.New("empty answer")

func (b *Bridge) defaultBackends() map[string]Backend {
	return map[string]Backend{"ai": b.askOllama, "aipro": b.askAipro, "gpt": b.askGPT}
}

// askOllama uses the local Ollama model.
func (b *Bridge) askOllama(ctx context.Context, question string, history [][2]string) (string, error) {
	messages := []map[string]string{{"role": "system", "content": b.cfg.System()}}
	for _, turn := range history {
		messages = append(messages, map[string]string{"role": "user", "content": turn[0]},
			map[string]string{"role": "assistant", "content": turn[1]})
	}
	messages = append(messages, map[string]string{"role": "user", "content": question})
	body := map[string]any{
		"model": b.cfg.OllamaModel, "stream": false, "think": false, "messages": messages,
		"options": map[string]int{"num_predict": 400}, "keep_alive": b.cfg.OllamaKeepAlive,
	}
	var res struct {
		Message struct {
			Content *string `json:"content"`
		} `json:"message"`
	}
	if err := httpJSON(ctx, "POST", b.cfg.OllamaURL+"/api/chat", body, nil, 120*time.Second, &res); err != nil {
		return "", err
	}
	if res.Message.Content == nil {
		return "", errors.New("unexpected Ollama response")
	}
	return *res.Message.Content, nil
}

// askAipro uses the Claude subscription through Claude Code, with no tools, a fixed model and effort.
func (b *Bridge) askAipro(ctx context.Context, question string, history [][2]string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.cfg.ClaudeBin, "-p", "--model", b.cfg.AiproModel,
		"--effort", b.cfg.AiproEffort, "--append-system-prompt", b.cfg.System(), "--tools", "")
	cmd.Stdin = strings.NewReader(Transcript(history, question))
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", errors.New(msg)
		}
		if msg := strings.TrimSpace(stdout.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

// askGPT uses a ChatGPT plan through the Codex CLI (sign in once with `codex login`).
func (b *Bridge) askGPT(ctx context.Context, question string, history [][2]string) (string, error) {
	out, err := os.CreateTemp("", "offping-*.txt")
	if err != nil {
		return "", err
	}
	out.Close()
	defer os.Remove(out.Name())
	ctx, cancel := context.WithTimeout(ctx, 240*time.Second)
	defer cancel()
	args := []string{"exec", "--skip-git-repo-check", "--ephemeral", "-s", "read-only", "--color", "never",
		"-o", out.Name()}
	if b.cfg.CodexModel != "" {
		args = append(args, "-m", b.cfg.CodexModel)
	}
	cmd := exec.CommandContext(ctx, b.cfg.CodexBin, append(args, "-")...)
	cmd.Stdin = strings.NewReader(b.cfg.System() + "\n\n" + Transcript(history, question))
	cmd.Dir = os.TempDir()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	data, _ := os.ReadFile(out.Name()) // re-read: codex may replace the file
	answer := strings.TrimSpace(string(data))
	if runErr != nil || answer == "" {
		msg := strings.TrimSpace(stderr.String())
		if r := []rune(msg); len(r) > 300 {
			msg = string(r[len(r)-300:])
		}
		if msg == "" {
			msg = "no answer"
		}
		return "", fmt.Errorf("%s", msg)
	}
	return answer, nil
}
