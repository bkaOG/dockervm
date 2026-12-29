package main

import (
	"time"

	"github.com/bkaOG/dockervm/internal/initconfig"
)

// maxBackoff caps the exponential restart backoff.
const maxBackoff = 30 * time.Second

// shouldRestart decides whether the workload should be restarted after
// exiting with the given code on the given attempt (1-based).
func shouldRestart(p initconfig.RestartPolicy, exitCode, attempt int) bool {
	if p.MaxRetries > 0 && attempt > p.MaxRetries {
		return false
	}
	switch p.Policy {
	case "always":
		return true
	case "on-failure", "":
		// Empty policy means the config predates restart support; the
		// historical behavior was "no restart", but builds now always set
		// an explicit policy. Treat empty as on-failure.
		return exitCode != 0
	case "no":
		return false
	default:
		return false
	}
}

// restartBackoff returns the delay before the next attempt: base backoff
// doubled per attempt, capped at maxBackoff.
func restartBackoff(p initconfig.RestartPolicy, attempt int) time.Duration {
	base := time.Duration(p.BackoffMs) * time.Millisecond
	if base <= 0 {
		base = time.Second
	}
	delay := base
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= maxBackoff {
			return maxBackoff
		}
	}
	if delay > maxBackoff {
		return maxBackoff
	}
	return delay
}
