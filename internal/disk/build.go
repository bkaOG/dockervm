package disk

import (
	"context"
	"fmt"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/bkaOG/dockervm/internal/runner"
)

// ESPFile maps a host file to a target path inside the EFI System Partition.
type ESPFile struct {
	Source string
	Target string // absolute path inside the ESP, e.g. /EFI/BOOT/BOOTX64.EFI
}

// ImageSpec describes one image build.
type ImageSpec struct {
	Path      string  // raw image file to create
	Layout    *Layout // partition layout
	RootfsDir string  // directory whose contents become the root filesystem
	ESPFiles  []ESPFile
	QCOW2Path string // optional: also convert to qcow2 at this path
	// FakerootState, when set, wraps the mkfs.ext4 invocation in
	// `fakeroot -i <state>` so file ownership captured during a fakeroot
	// tar extraction is preserved in the filesystem.
	FakerootState string
}

// Builder constructs disk images via external tools.
type Builder struct {
	R runner.Runner
}

// Build creates the raw image (sparse file), partitions it, creates and
// populates both filesystems, copies the ESP files, and optionally converts
// to qcow2. No step requires root. On failure the partial image files are
// removed so a failed build never leaves a bootable-looking artifact behind.
func (b *Builder) Build(ctx context.Context, spec ImageSpec) (err error) {
	l := spec.Layout
	if l == nil {
		return fmt.Errorf("nil layout")
	}
	defer func() {
		if err != nil {
			_ = os.Remove(spec.Path)
			if spec.QCOW2Path != "" {
				_ = os.Remove(spec.QCOW2Path)
			}
		}
	}()

	f, err := os.OpenFile(spec.Path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create image: %w", err)
	}
	if err := f.Truncate(l.TotalBytes); err != nil {
		f.Close()
		return fmt.Errorf("size image: %w", err)
	}
	if err := f.Close(); err != nil {
		return err
	}

	if err := b.R.Run(ctx, runner.Command{
		Name:  "sfdisk",
		Args:  []string{spec.Path},
		Stdin: []byte(l.SFDiskScript()),
	}, nil); err != nil {
		return fmt.Errorf("partition image: %w", err)
	}

	if err := b.makeRootFS(ctx, spec); err != nil {
		return err
	}
	if err := b.makeESP(ctx, spec); err != nil {
		return err
	}

	if spec.QCOW2Path != "" {
		if err := b.R.Run(ctx, runner.Command{
			Name: "qemu-img",
			Args: []string{"convert", "-f", "raw", "-O", "qcow2", spec.Path, spec.QCOW2Path},
		}, nil); err != nil {
			return fmt.Errorf("convert to qcow2: %w", err)
		}
	}
	return nil
}

func (b *Builder) makeRootFS(ctx context.Context, spec ImageSpec) error {
	l := spec.Layout
	args := []string{
		"-F", "-q",
		"-b", "4096",
		"-L", "root",
		"-E", fmt.Sprintf("offset=%d", l.RootStart),
		"-d", spec.RootfsDir,
		spec.Path,
		strconv.FormatInt(l.RootBytes/4096, 10),
	}
	cmd := runner.Command{Name: "mkfs.ext4", Args: args}
	if spec.FakerootState != "" {
		cmd = runner.Command{
			Name: "fakeroot",
			Args: append([]string{"-i", spec.FakerootState, "mkfs.ext4"}, args...),
		}
	}
	if err := b.R.Run(ctx, cmd, nil); err != nil {
		return fmt.Errorf("create root filesystem: %w", err)
	}
	return nil
}

func (b *Builder) makeESP(ctx context.Context, spec ImageSpec) error {
	l := spec.Layout
	if err := b.R.Run(ctx, runner.Command{
		Name: "mkfs.vfat",
		Args: []string{
			"--offset", strconv.FormatInt(l.ESPStart/SectorSize, 10),
			"-F", "32",
			"-n", "ESP",
			spec.Path,
			strconv.FormatInt(l.ESPBytes/1024, 10),
		},
	}, nil); err != nil {
		return fmt.Errorf("create ESP filesystem: %w", err)
	}

	img := fmt.Sprintf("%s@@%d", spec.Path, l.ESPStart)
	env := []string{"MTOOLS_SKIP_CHECK=1"}

	for _, dir := range espDirs(spec.ESPFiles) {
		if err := b.R.Run(ctx, runner.Command{
			Name: "mmd",
			Args: []string{"-i", img, "::" + dir},
			Env:  env,
		}, nil); err != nil {
			return fmt.Errorf("create ESP directory %s: %w", dir, err)
		}
	}
	for _, f := range spec.ESPFiles {
		if err := b.R.Run(ctx, runner.Command{
			Name: "mcopy",
			Args: []string{"-o", "-i", img, f.Source, "::" + f.Target},
			Env:  env,
		}, nil); err != nil {
			return fmt.Errorf("copy %s into ESP: %w", f.Target, err)
		}
	}
	return nil
}

// espDirs returns all parent directories of the ESP file targets, ordered so
// that parents always come before their children.
func espDirs(files []ESPFile) []string {
	seen := map[string]bool{}
	var dirs []string
	for _, f := range files {
		for d := path.Dir(f.Target); d != "/" && d != "."; d = path.Dir(d) {
			if !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	sort.Slice(dirs, func(i, j int) bool {
		di := strings.Count(dirs[i], "/")
		dj := strings.Count(dirs[j], "/")
		if di != dj {
			return di < dj
		}
		return dirs[i] < dirs[j]
	})
	return dirs
}
