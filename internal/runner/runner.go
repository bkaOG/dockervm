// Package runner abstracts execution of external commands so that pipeline
// logic can be tested with a recording fake.
package runner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
)

// Command describes a single external command invocation.
type Command struct {
	Name  string
	Args  []string
	Stdin []byte
	Env   []string
}

// String renders the command in a shell-quoted, log-friendly form. It is
// also used as the lookup key in Fake.
func (c Command) String() string {
	parts := make([]string, 0, len(c.Args)+1)
	parts = append(parts, c.Name)
	for _, a := range c.Args {
		if strings.ContainsAny(a, " \t\"'") {
			parts = append(parts, fmt.Sprintf("%q", a))
		} else {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " ")
}

// Runner executes external commands.
type Runner interface {
	// Run executes cmd, streaming its stdout to w (nil discards it).
	Run(ctx context.Context, cmd Command, w io.Writer) error
	// Output executes cmd and returns its stdout.
	Output(ctx context.Context, cmd Command) ([]byte, error)
}

// Exec is a Runner backed by os/exec.
type Exec struct {
	// Stderr receives command stderr. Nil means os.Stderr.
	Stderr io.Writer
}

func (e Exec) newCmd(ctx context.Context, cmd Command) *exec.Cmd {
	c := exec.CommandContext(ctx, cmd.Name, cmd.Args...)
	if cmd.Stdin != nil {
		c.Stdin = bytes.NewReader(cmd.Stdin)
	}
	c.Env = append(os.Environ(), cmd.Env...)
	c.Stderr = e.Stderr
	if c.Stderr == nil {
		c.Stderr = os.Stderr
	}
	return c
}

func (e Exec) Run(ctx context.Context, cmd Command, w io.Writer) error {
	// Fail with an actionable message when the executable is missing
	// instead of the bare exec.Error ("executable file not found").
	if _, err := exec.LookPath(cmd.Name); err != nil {
		return fmt.Errorf("%s: executable %q not found in PATH (install it, or pass its path via the corresponding flag): %w", cmd, cmd.Name, err)
	}
	c := e.newCmd(ctx, cmd)
	if w != nil {
		c.Stdout = w
	}
	slog.Debug("exec", "cmd", cmd.String())
	if err := c.Run(); err != nil {
		slog.Debug("exec failed", "cmd", cmd.String(), "error", err)
		return fmt.Errorf("%s: %w", cmd, err)
	}
	return nil
}

func (e Exec) Output(ctx context.Context, cmd Command) ([]byte, error) {
	var buf bytes.Buffer
	if err := e.Run(ctx, cmd, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Fake is a Runner that records every call and returns programmed outputs.
// Hook, when set, runs after recording and may produce side effects (such as
// creating files a real command would have created).
type Fake struct {
	Calls   []Command
	Outputs map[string][]byte
	Errors  map[string]error
	Hook    func(cmd Command, stdout io.Writer) error
}

func (f *Fake) record(cmd Command, stdout io.Writer) error {
	f.Calls = append(f.Calls, cmd)
	if f.Hook != nil {
		if err := f.Hook(cmd, stdout); err != nil {
			return err
		}
	}
	if err, ok := f.Errors[cmd.String()]; ok {
		return err
	}
	if out, ok := f.Outputs[cmd.String()]; ok && stdout != nil {
		_, _ = stdout.Write(out)
	}
	return nil
}

func (f *Fake) Run(ctx context.Context, cmd Command, w io.Writer) error {
	return f.record(cmd, w)
}

func (f *Fake) Output(ctx context.Context, cmd Command) ([]byte, error) {
	if err := f.record(cmd, nil); err != nil {
		return nil, err
	}
	return f.Outputs[cmd.String()], nil
}

// Commands returns the recorded calls rendered as strings.
func (f *Fake) Commands() []string {
	out := make([]string, len(f.Calls))
	for i, c := range f.Calls {
		out[i] = c.String()
	}
	return out
}
