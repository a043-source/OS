// Package testutil provides test fakes for host command execution. It is only
// imported by tests.
package testutil

import (
	"context"
	"errors"
	"sync"
)

// Call records one command invocation.
type Call struct {
	Name  string
	Args  []string
	Input []byte
	// AutoInput is true when the runner supplied an input buffer that is not
	// copied here (for example nil vs empty). Input is only recorded when
	// RecordInput is set or non-nil.
}

// FakeRunner records commands and returns canned results from Handler. When
// Handler is nil every command succeeds with empty output. LookPathHandler can
// override executable lookup; by default a fake /usr/bin/<name> path is
// returned.
type FakeRunner struct {
	mu              sync.Mutex
	calls           []Call
	Handler         func(name string, args []string, input []byte) (string, error)
	LookPathHandler func(name string) (string, error)
}

// Run records and handles a command without input.
func (f *FakeRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	return f.RunWithInput(ctx, nil, name, args...)
}

// RunWithInput records and handles a command with stdin.
func (f *FakeRunner) RunWithInput(ctx context.Context, input []byte, name string, args ...string) (string, error) {
	call := Call{Name: name, Args: append([]string(nil), args...)}
	if input != nil {
		call.Input = append([]byte(nil), input...)
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if f.Handler != nil {
		return f.Handler(name, args, input)
	}
	return "", nil
}

// LookPath resolves an executable name.
func (f *FakeRunner) LookPath(name string) (string, error) {
	if f.LookPathHandler != nil {
		return f.LookPathHandler(name)
	}
	return "/usr/bin/" + name, nil
}

// Calls returns a copy of all recorded invocations.
func (f *FakeRunner) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Call, len(f.calls))
	for i, c := range f.calls {
		c.Args = append([]string(nil), c.Args...)
		c.Input = append([]byte(nil), c.Input...)
		out[i] = c
	}
	return out
}

// CallsNamed returns all recorded invocations of one executable.
func (f *FakeRunner) CallsNamed(name string) []Call {
	var out []Call
	for _, c := range f.Calls() {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// Reset clears recorded calls.
func (f *FakeRunner) Reset() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

// ErrNotFound can be returned from LookPathHandler to simulate a missing tool.
var ErrNotFound = errors.New("executable file not found in PATH")
