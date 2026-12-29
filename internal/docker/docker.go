// Package docker builds, pulls, inspects, and exports Docker images via the
// docker CLI.
package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/bkaOG/dockervm/internal/runner"
)

// ImageConfig mirrors the subset of `docker image inspect` .Config that
// dockervm needs.
type ImageConfig struct {
	Entrypoint   []string            `json:"Entrypoint"`
	Cmd          []string            `json:"Cmd"`
	Env          []string            `json:"Env"`
	WorkingDir   string              `json:"WorkingDir"`
	User         string              `json:"User"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts"`
}

// Port captures one exposed port with its protocol.
type Port struct {
	Number int
	Proto  string
}

// Ports converts the image's ExposedPorts map ("80/tcp") into a sorted list
// of ports.
func (c *ImageConfig) Ports() []Port {
	var ports []Port
	for spec := range c.ExposedPorts {
		number, proto, ok := strings.Cut(spec, "/")
		if !ok {
			number, proto = spec, "tcp"
		}
		n, err := strconv.Atoi(number)
		if err != nil || n <= 0 || n > 65535 {
			continue
		}
		if proto != "tcp" && proto != "udp" {
			proto = "tcp"
		}
		ports = append(ports, Port{Number: n, Proto: proto})
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].Number != ports[j].Number {
			return ports[i].Number < ports[j].Number
		}
		return ports[i].Proto < ports[j].Proto
	})
	return ports
}

// Client talks to the docker CLI.
type Client struct {
	R      runner.Runner
	Binary string // defaults to "docker"
	// Stdout receives output of interactive commands (build, pull). Nil
	// discards it.
	Stdout io.Writer
}

func (c *Client) command(args ...string) runner.Command {
	bin := c.Binary
	if bin == "" {
		bin = "docker"
	}
	return runner.Command{Name: bin, Args: args}
}

// Build runs docker build.
func (c *Client) Build(ctx context.Context, tag, dockerfile, contextDir string) error {
	return c.R.Run(ctx, c.command("build", "-t", tag, "-f", dockerfile, contextDir), c.Stdout)
}

// ImageExists reports whether the image is available locally.
func (c *Client) ImageExists(ctx context.Context, image string) bool {
	_, err := c.R.Output(ctx, c.command("image", "inspect", image))
	return err == nil
}

// Pull runs docker pull.
func (c *Client) Pull(ctx context.Context, image string) error {
	return c.R.Run(ctx, c.command("pull", image), c.Stdout)
}

// EnsureImage pulls the image if it is not present locally.
func (c *Client) EnsureImage(ctx context.Context, image string) error {
	if c.ImageExists(ctx, image) {
		return nil
	}
	return c.Pull(ctx, image)
}

// InspectConfig returns the image configuration (entrypoint, cmd, env, ...).
func (c *Client) InspectConfig(ctx context.Context, image string) (*ImageConfig, error) {
	out, err := c.R.Output(ctx, c.command("image", "inspect", image, "--format", "{{json .Config}}"))
	if err != nil {
		return nil, fmt.Errorf("inspect image %s: %w", image, err)
	}
	s := strings.TrimSpace(string(out))
	var cfg ImageConfig
	if strings.HasPrefix(s, "[") {
		var arr []ImageConfig
		if err := json.Unmarshal(out, &arr); err != nil {
			return nil, fmt.Errorf("parse image config of %s: %w", image, err)
		}
		if len(arr) == 0 {
			return nil, fmt.Errorf("image %s: empty inspect output", image)
		}
		cfg = arr[0]
	} else if err := json.Unmarshal(out, &cfg); err != nil {
		return nil, fmt.Errorf("parse image config of %s: %w", image, err)
	}
	return &cfg, nil
}

// ExportRootfs creates a temporary container from the image and exports its
// flattened root filesystem to tarPath. The returned cleanup function removes
// the temporary container; callers should defer it.
func (c *Client) ExportRootfs(ctx context.Context, image, tarPath string) (cleanup func(), err error) {
	var randBytes [6]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		return nil, err
	}
	name := "dockervm-export-" + hex.EncodeToString(randBytes[:])

	if err := c.R.Run(ctx, c.command("create", "--name", name, image), nil); err != nil {
		return nil, fmt.Errorf("create export container: %w", err)
	}
	cleanup = func() {
		_ = c.R.Run(context.Background(), c.command("rm", "-f", name), nil)
	}
	if err := c.R.Run(ctx, c.command("export", "-o", tarPath, name), nil); err != nil {
		cleanup()
		return nil, fmt.Errorf("export rootfs: %w", err)
	}
	return cleanup, nil
}
