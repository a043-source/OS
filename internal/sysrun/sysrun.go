// Package sysrun runs host commands for OldPC2Cloud.
//
// Production code uses ExecRunner. Tests use fake implementations. When the
// application is started with an alternate root (preview mode), GuardedRunner
// prevents any command from touching the host.
package sysrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// ErrDisabled is returned by GuardedRunner. It means the caller runs against an
// alternate filesystem root and host mutations are not allowed.
var ErrDisabled = errors.New("host commands are disabled with an alternate root")

// Runner is the command execution boundary used by all system packages.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
	RunWithInput(ctx context.Context, input []byte, name string, args ...string) (string, error)
	LookPath(name string) (string, error)
}

// ExecRunner executes real host commands.
type ExecRunner struct{}

// Run runs a command and returns its combined output.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	return ExecRunner{}.RunWithInput(ctx, nil, name, args...)
}

// RawRunner is implemented by runners that can return command output without
// whitespace normalization. Structured parsers (for example nmcli --terse)
// must keep line boundaries and empty fields, so they use RunRawOutput.
type RawRunner interface {
	RunRaw(ctx context.Context, name string, args ...string) (string, error)
}

// RunRawOutput runs a command and returns its output with line breaks and
// inner spacing preserved. Runners without raw support fall back to Run.
func RunRawOutput(ctx context.Context, r Runner, name string, args ...string) (string, error) {
	if raw, ok := r.(RawRunner); ok {
		return raw.RunRaw(ctx, name, args...)
	}
	return r.Run(ctx, name, args...)
}

// RunRaw runs a command and returns its combined output as-is (trimmed only at
// the outer edges). Error messages carry a short one-line summary.
func (ExecRunner) RunRaw(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		summary := strings.Join(strings.Fields(text), " ")
		if len(summary) > 600 {
			summary = summary[:597] + "..."
		}
		if summary != "" {
			return text, fmt.Errorf("%s failed: %w: %s", name, err, summary)
		}
		return text, fmt.Errorf("%s failed: %w", name, err)
	}
	return text, nil
}

// RunWithInput runs a command with data on standard input. Use this for
// secrets such as chpasswd input; secrets never belong in argv.
func (ExecRunner) RunWithInput(ctx context.Context, input []byte, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	out, err := cmd.CombinedOutput()
	text := strings.Join(strings.Fields(string(out)), " ")
	if len(text) > 600 {
		text = text[:597] + "..."
	}
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("%s failed: %w: %s", name, err, text)
		}
		return text, fmt.Errorf("%s failed: %w", name, err)
	}
	return strings.TrimSpace(text), nil
}

// LookPath finds a host executable.
func (ExecRunner) LookPath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s not found: %w", name, err)
	}
	return path, nil
}

// GuardedRunner refuses every command. It is used for preview roots so that a
// developer can inspect the UI without changing the host.
type GuardedRunner struct{}

// Run always returns ErrDisabled.
func (GuardedRunner) Run(context.Context, string, ...string) (string, error) {
	return "", ErrDisabled
}

// RunWithInput always returns ErrDisabled.
func (GuardedRunner) RunWithInput(context.Context, []byte, string, ...string) (string, error) {
	return "", ErrDisabled
}

// LookPath always returns ErrDisabled.
func (GuardedRunner) LookPath(string) (string, error) {
	return "", ErrDisabled
}
