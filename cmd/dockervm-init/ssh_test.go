package main

import (
	"os"
	"reflect"
	"testing"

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
