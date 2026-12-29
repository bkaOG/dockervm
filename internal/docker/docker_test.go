package docker

import (
	"context"
	"strings"
	"testing"

	"github.com/bkaOG/dockervm/internal/runner"
)

func cmdKey(name string, args ...string) string {
	return runner.Command{Name: name, Args: args}.String()
}

func TestInspectConfigObject(t *testing.T) {
	fake := &runner.Fake{Outputs: map[string][]byte{
		cmdKey("docker", "image", "inspect", "nginx:alpine", "--format", "{{json .Config}}"): []byte(
			`{"Entrypoint":["/docker-entrypoint.sh"],"Cmd":["nginx","-g","daemon off;"],"Env":["PATH=/usr/bin"],"WorkingDir":"/app","User":"nginx"}`),
	}}
	c := &Client{R: fake}
	cfg, err := c.InspectConfig(context.Background(), "nginx:alpine")
	if err != nil {
		t.Fatalf("InspectConfig: %v", err)
	}
	if len(cfg.Entrypoint) != 1 || cfg.Entrypoint[0] != "/docker-entrypoint.sh" {
		t.Errorf("Entrypoint = %v", cfg.Entrypoint)
	}
	if len(cfg.Cmd) != 3 || cfg.Cmd[2] != "daemon off;" {
		t.Errorf("Cmd = %v", cfg.Cmd)
	}
	if cfg.WorkingDir != "/app" || cfg.User != "nginx" {
		t.Errorf("WorkingDir/User = %q/%q", cfg.WorkingDir, cfg.User)
	}
}

func TestInspectConfigArray(t *testing.T) {
	fake := &runner.Fake{Outputs: map[string][]byte{
		cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(
			`[{"Cmd":["/bin/sh"],"Env":null}]`),
	}}
	c := &Client{R: fake}
	cfg, err := c.InspectConfig(context.Background(), "img")
	if err != nil {
		t.Fatalf("InspectConfig: %v", err)
	}
	if len(cfg.Cmd) != 1 || cfg.Cmd[0] != "/bin/sh" {
		t.Errorf("Cmd = %v", cfg.Cmd)
	}
}

func TestInspectConfigInvalidJSON(t *testing.T) {
	fake := &runner.Fake{Outputs: map[string][]byte{
		cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`not json`),
	}}
	c := &Client{R: fake}
	if _, err := c.InspectConfig(context.Background(), "img"); err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestEnsureImagePresent(t *testing.T) {
	fake := &runner.Fake{Outputs: map[string][]byte{
		cmdKey("docker", "image", "inspect", "img"): []byte(`[{}]`),
	}}
	c := &Client{R: fake}
	if err := c.EnsureImage(context.Background(), "img"); err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	for _, call := range fake.Commands() {
		if strings.HasPrefix(call, "docker pull") {
			t.Errorf("unexpected pull for present image: %s", call)
		}
	}
}

func TestEnsureImagePullsWhenMissing(t *testing.T) {
	fake := &runner.Fake{Errors: map[string]error{
		cmdKey("docker", "image", "inspect", "img"): errNotFound,
	}}
	c := &Client{R: fake}
	if err := c.EnsureImage(context.Background(), "img"); err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	cmds := fake.Commands()
	if len(cmds) != 2 || cmds[1] != "docker pull img" {
		t.Errorf("commands = %v, want [inspect, pull]", cmds)
	}
}

func TestBuildCommand(t *testing.T) {
	fake := &runner.Fake{}
	c := &Client{R: fake}
	if err := c.Build(context.Background(), "mytag", "/src/Dockerfile", "/src"); err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := "docker build -t mytag -f /src/Dockerfile /src"
	if len(fake.Commands()) != 1 || fake.Commands()[0] != want {
		t.Errorf("commands = %v, want [%q]", fake.Commands(), want)
	}
}

func TestExportRootfsSequence(t *testing.T) {
	fake := &runner.Fake{}
	c := &Client{R: fake}
	cleanup, err := c.ExportRootfs(context.Background(), "img", "/tmp/rootfs.tar")
	if err != nil {
		t.Fatalf("ExportRootfs: %v", err)
	}
	cmds := fake.Commands()
	if len(cmds) != 2 {
		t.Fatalf("commands = %v", cmds)
	}
	if !strings.HasPrefix(cmds[0], "docker create --name dockervm-export-") ||
		!strings.HasSuffix(cmds[0], " img") {
		t.Errorf("create command = %q", cmds[0])
	}
	// Extract the generated container name and verify export/rm use it.
	name := strings.TrimSuffix(strings.TrimPrefix(cmds[0], "docker create --name "), " img")
	if cmds[1] != "docker export -o /tmp/rootfs.tar "+name {
		t.Errorf("export command = %q", cmds[1])
	}
	cleanup()
	if got := fake.Commands()[2]; got != "docker rm -f "+name {
		t.Errorf("cleanup command = %q", got)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

const errNotFound = errString("no such image")

func TestPorts(t *testing.T) {
	cfg := &ImageConfig{ExposedPorts: map[string]struct{}{
		"80/tcp":    {},
		"53/udp":    {},
		"443/tcp":   {},
		"bad":       {},
		"99999/tcp": {},
		"22/sctp":   {},
	}}
	ports := cfg.Ports()
	want := []Port{{22, "tcp"}, {53, "udp"}, {80, "tcp"}, {443, "tcp"}}
	if len(ports) != len(want) {
		t.Fatalf("Ports = %+v, want %+v", ports, want)
	}
	for i, p := range want {
		if ports[i] != p {
			t.Errorf("Ports[%d] = %+v, want %+v", i, ports[i], p)
		}
	}

	empty := &ImageConfig{}
	if got := empty.Ports(); len(got) != 0 {
		t.Errorf("empty Ports = %+v", got)
	}
}
