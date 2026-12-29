// Package logging sets up structured logging (log/slog) for the dockervm
// CLI. Diagnostics go to stderr; product output (generated job files,
// scripts, summaries) stays on stdout. The default level is Warn so normal
// runs are quiet; --verbose enables Info/Debug progress logging, and
// --log-format json emits structured logs for CI aggregation.
package logging

import (
	"log/slog"
	"os"
	"strings"
)

// Init configures the default slog logger. verbose enables Info/Debug
// levels; format is "text" (default) or "json".
func Init(verbose bool, format string) {
	level := slog.LevelWarn
	if verbose {
		level = slog.LevelDebug
	}
	opts := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	if strings.EqualFold(format, "json") {
		handler = slog.NewJSONHandler(os.Stderr, opts)
	} else {
		handler = slog.NewTextHandler(os.Stderr, opts)
	}
	slog.SetDefault(slog.New(handler))
}
