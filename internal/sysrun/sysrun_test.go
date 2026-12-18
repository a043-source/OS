package sysrun

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestExecRunnerRunsCommandsAndInput(t *testing.T) {
	ctx := context.Background()
	r := ExecRunner{}
	out, err := r.Run(ctx, "sh", "-c", "printf 'hello   %s' world")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "hello world" {
		t.Errorf("Run output = %q, want %q (whitespace normalized)", out, "hello world")
	}

	out, err = r.RunWithInput(ctx, []byte("secret-value"), "sh", "-c", "cat")
	if err != nil {
		t.Fatalf("RunWithInput: %v", err)
	}
	if out != "secret-value" {
		t.Errorf("RunWithInput output = %q", out)
	}

	if _, err := r.Run(ctx, "sh", "-c", "printf 'some failure detail' >&2; exit 3"); err == nil {
		t.Fatal("failing command returned no error")
	} else if !strings.Contains(err.Error(), "some failure detail") {
		t.Errorf("error does not include command output: %v", err)
	}

	path, err := r.LookPath("sh")
	if err != nil || path == "" {
		t.Fatalf("LookPath(sh) = %q, %v", path, err)
	}
	if _, err := r.LookPath("oldpc2cloud-no-such-binary-xyz"); err == nil {
		t.Fatal("LookPath succeeded for a missing binary")
	}
}

func TestGuardedRunnerRefusesAllHostCommands(t *testing.T) {
	ctx := context.Background()
	g := GuardedRunner{}
	if out, err := g.Run(ctx, "systemctl", "reboot"); !errors.Is(err, ErrDisabled) || out != "" {
		t.Errorf("Run = %q, %v; want ErrDisabled", out, err)
	}
	if out, err := g.RunWithInput(ctx, []byte("x"), "chpasswd"); !errors.Is(err, ErrDisabled) || out != "" {
		t.Errorf("RunWithInput = %q, %v; want ErrDisabled", out, err)
	}
	if path, err := g.LookPath("systemctl"); !errors.Is(err, ErrDisabled) || path != "" {
		t.Errorf("LookPath = %q, %v; want ErrDisabled", path, err)
	}
}
