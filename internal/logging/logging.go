// Package logging sets up structured logging (log/slog) for the dockervm
// CLI. Diagnostics go to stderr; product output (generated job files,
// scripts, summaries) stays on stdout. The default level is Warn so normal
// runs are quiet; --verbose enables Info/Debug progress logging, and
// --log-format json emits structured logs for CI aggregation.
package logging

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
)

// Init configures the default slog logger. verbose enables Info/Debug
// levels; format is "text" (default) or "json". An unknown format is
// rejected so typos fail loudly instead of silently falling back.
func Init(verbose bool, format string) error {
	level := slog.LevelWarn
	if verbose {
		level = slog.LevelDebug
	}
	opts := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	switch strings.ToLower(format) {
	case "", "text":
		handler = slog.NewTextHandler(os.Stderr, opts)
	case "json":
		handler = slog.NewJSONHandler(os.Stderr, opts)
	default:
		return fmt.Errorf("invalid log format %q (want text or json)", format)
	}
	slog.SetDefault(slog.New(handler))
	return nil
}
