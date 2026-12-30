package sysrun

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func requireShell(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("shell integration test requires sh: %v", err)
	}
}

func TestExecRunnerRunsCommandsAndInput(t *testing.T) {
	requireShell(t)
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

func TestExecRunnerRunRawPreservesLines(t *testing.T) {
	requireShell(t)
	ctx := context.Background()
	r := ExecRunner{}
	out, err := r.RunRaw(ctx, "sh", "-c", "printf 'eth0:ethernet:connected:Wired  connection 1\nwlan0:wifi:disconnected:\n\nlo:loopback:unmanaged:'")
	if err != nil {
		t.Fatalf("RunRaw: %v", err)
	}
	want := "eth0:ethernet:connected:Wired  connection 1\nwlan0:wifi:disconnected:\n\nlo:loopback:unmanaged:"
	if out != want {
		t.Errorf("RunRaw output = %q, want %q", out, want)
	}
	if _, err := r.RunRaw(ctx, "sh", "-c", "printf 'line one\nline two\n' >&2; exit 3"); err == nil {
		t.Fatal("failing raw command returned no error")
	} else if !strings.Contains(err.Error(), "line one line two") || strings.Contains(err.Error(), "\n") {
		t.Errorf("raw error should carry a one-line summary: %q", err.Error())
	}
}

func TestRunRawOutputFallsBackForOtherRunners(t *testing.T) {
	if _, err := RunRawOutput(context.Background(), GuardedRunner{}, "nmcli", "device", "status"); !errors.Is(err, ErrDisabled) {
		t.Errorf("GuardedRunner raw fallback error = %v, want ErrDisabled", err)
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
