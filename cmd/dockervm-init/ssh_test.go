package main

import (
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/bkaOG/dockervm/internal/initconfig"
	"github.com/bkaOG/dockervm/internal/ssh"
)

func TestSSHDArgs(t *testing.T) {
	got := sshdArgs(initconfig.SSHConfig{Enabled: true, Port: 22})
	want := []string{"-D", "-e", "-f", ssh.GuestConfigPath}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sshdArgs = %v, want %v", got, want)
	}
}

func TestStartSSHDMissingBinary(t *testing.T) {
	// /usr/sbin/sshd does not exist in the test environment; guard against
	// hosts that have one installed.
	if _, err := os.Stat(ssh.GuestSSHDPath); err == nil {
		t.Skip("host has sshd installed; cannot test missing-binary path")
	}
	if svc := startSSHD(initconfig.SSHConfig{Enabled: true}); svc != nil {
		t.Error("expected nil service when sshd is missing")
	}
}

func TestServiceBackoff(t *testing.T) {
	for _, tc := range []struct {
		failures int
		want     time.Duration
	}{
		{1, time.Second},
		{2, 2 * time.Second},
		{3, 4 * time.Second},
		{10, 30 * time.Second}, // capped
		{100, 30 * time.Second},
	} {
		if got := serviceBackoff(tc.failures); got != tc.want {
			t.Errorf("serviceBackoff(%d) = %s, want %s", tc.failures, got, tc.want)
		}
	}
}
