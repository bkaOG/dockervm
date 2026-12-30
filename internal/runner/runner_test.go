package runner

import (
	"context"
	"strings"
	"testing"
)

func TestExecCommandNotFound(t *testing.T) {
	e := Exec{}
	err := e.Run(context.Background(), Command{Name: "dockervm-no-such-binary-xyz"}, nil)
	if err == nil {
		t.Fatal("expected error for missing executable")
	}
	if !strings.Contains(err.Error(), "not found in PATH") {
		t.Errorf("error should mention PATH lookup failure: %v", err)
	}
}

func TestExecRunSuccess(t *testing.T) {
	e := Exec{}
	if err := e.Run(context.Background(), Command{Name: "true"}, nil); err != nil {
		t.Errorf("run true: %v", err)
	}
	out, err := e.Output(context.Background(), Command{Name: "echo", Args: []string{"hello"}})
	if err != nil {
		t.Fatalf("output echo: %v", err)
	}
	if strings.TrimSpace(string(out)) != "hello" {
		t.Errorf("output = %q, want hello", out)
	}
}
