package logging

import (
	"log/slog"
	"testing"
)

func TestInit(t *testing.T) {
	for _, tc := range []struct {
		verbose bool
		format  string
	}{
		{false, "text"},
		{true, "text"},
		{false, "json"},
		{true, "json"},
		{true, "JSON"}, // case-insensitive
	} {
		Init(tc.verbose, tc.format)
		if slog.Default() == nil {
			t.Errorf("Init(%v, %q): default logger is nil", tc.verbose, tc.format)
		}
	}
}

// TestDefaultLevelIsQuiet verifies the default (non-verbose) configuration
// suppresses Info/Debug records — normal runs stay quiet, warnings show.
func TestDefaultLevelIsQuiet(t *testing.T) {
	Init(false, "text")
	if slog.Default().Enabled(t.Context(), slog.LevelInfo) {
		t.Error("Info should be disabled without --verbose")
	}
	if slog.Default().Enabled(t.Context(), slog.LevelDebug) {
		t.Error("Debug should be disabled without --verbose")
	}
	if !slog.Default().Enabled(t.Context(), slog.LevelWarn) {
		t.Error("Warn should be enabled by default")
	}

	Init(true, "text")
	if !slog.Default().Enabled(t.Context(), slog.LevelDebug) {
		t.Error("Debug should be enabled with --verbose")
	}
}

func TestInitInvalidFormat(t *testing.T) {
	if err := Init(false, "xml"); err == nil {
		t.Error("expected error for invalid log format")
	}
	if err := Init(false, "text"); err != nil {
		t.Errorf("text format should be accepted: %v", err)
	}
	if err := Init(false, "json"); err != nil {
		t.Errorf("json format should be accepted: %v", err)
	}
}
