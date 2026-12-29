package main

import (
	"testing"
	"time"

	"github.com/bkaOG/dockervm/internal/initconfig"
)

func TestShouldRestart(t *testing.T) {
	cases := []struct {
		name     string
		policy   initconfig.RestartPolicy
		exitCode int
		attempt  int
		want     bool
	}{
		{"always restarts on success", initconfig.RestartPolicy{Policy: "always"}, 0, 1, true},
		{"always restarts on failure", initconfig.RestartPolicy{Policy: "always"}, 1, 1, true},
		{"on-failure restarts on crash", initconfig.RestartPolicy{Policy: "on-failure"}, 1, 1, true},
		{"on-failure restarts on signal", initconfig.RestartPolicy{Policy: "on-failure"}, 137, 1, true},
		{"on-failure does not restart clean exit", initconfig.RestartPolicy{Policy: "on-failure"}, 0, 1, false},
		{"no never restarts", initconfig.RestartPolicy{Policy: "no"}, 1, 1, false},
		{"max retries reached", initconfig.RestartPolicy{Policy: "always", MaxRetries: 3}, 1, 4, false},
		{"max retries not reached", initconfig.RestartPolicy{Policy: "always", MaxRetries: 3}, 1, 3, true},
		{"unlimited retries", initconfig.RestartPolicy{Policy: "always", MaxRetries: 0}, 1, 1000, true},
		{"empty policy treated as on-failure", initconfig.RestartPolicy{}, 1, 1, true},
		{"empty policy clean exit", initconfig.RestartPolicy{}, 0, 1, false},
		{"unknown policy does not restart", initconfig.RestartPolicy{Policy: "bogus"}, 1, 1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shouldRestart(c.policy, c.exitCode, c.attempt); got != c.want {
				t.Errorf("shouldRestart(%+v, %d, %d) = %v, want %v",
					c.policy, c.exitCode, c.attempt, got, c.want)
			}
		})
	}
}

func TestRestartBackoff(t *testing.T) {
	p := initconfig.RestartPolicy{BackoffMs: 1000}
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{1, time.Second},
		{2, 2 * time.Second},
		{3, 4 * time.Second},
		{4, 8 * time.Second},
		{5, 16 * time.Second},
		{6, 30 * time.Second}, // capped
		{10, 30 * time.Second},
	}
	for _, c := range cases {
		if got := restartBackoff(p, c.attempt); got != c.want {
			t.Errorf("restartBackoff(attempt=%d) = %s, want %s", c.attempt, got, c.want)
		}
	}
	// Zero backoff defaults to 1s base.
	if got := restartBackoff(initconfig.RestartPolicy{}, 1); got != time.Second {
		t.Errorf("zero backoff = %s, want 1s", got)
	}
}
