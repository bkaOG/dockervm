package disk

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/bkaOG/dockervm/internal/runner"
)

func testLayout(t *testing.T) *Layout {
	t.Helper()
	l, err := ComputeLayout(256<<20, 32<<20, testDiskUUID, testESPUUID, testRootUUID)
	if err != nil {
		t.Fatalf("ComputeLayout: %v", err)
	}
	return l
}

func TestBuilderBuild(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "disk.img")
	qcow2Path := filepath.Join(tmp, "disk.qcow2")
	rootfs := filepath.Join(tmp, "rootfs")
	if err := os.MkdirAll(rootfs, 0o755); err != nil {
		t.Fatal(err)
	}
	kernel := filepath.Join(tmp, "vmlinuz")
	if err := os.WriteFile(kernel, []byte("fake-kernel"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := &runner.Fake{}
	b := &Builder{R: fake}
	l := testLayout(t)

	err := b.Build(context.Background(), ImageSpec{
		Path:      imgPath,
		Layout:    l,
		RootfsDir: rootfs,
		ESPFiles: []ESPFile{
			{Source: kernel, Target: "/EFI/BOOT/BOOTX64.EFI"},
			{Source: kernel, Target: "/vmlinuz"},
			{Source: kernel, Target: "/loader/entries/dockervm.conf"},
		},
		QCOW2Path: qcow2Path,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// The raw image must be a real sparse file of the layout size.
	st, err := os.Stat(imgPath)
	if err != nil {
		t.Fatalf("image not created: %v", err)
	}
	if st.Size() != l.TotalBytes {
		t.Errorf("image size = %d, want %d", st.Size(), l.TotalBytes)
	}

	cmds := fake.Commands()
	joined := strings.Join(cmds, "\n")

	// 1. sfdisk with the layout script on stdin.
	if len(fake.Calls) == 0 || fake.Calls[0].Name != "sfdisk" {
		t.Fatalf("first command = %v, want sfdisk", cmds)
	}
	if string(fake.Calls[0].Stdin) != l.SFDiskScript() {
		t.Errorf("sfdisk stdin mismatch:\n%s", fake.Calls[0].Stdin)
	}

	// 2. mkfs.ext4 with offset and rootfs population.
	wantMkfs := "mkfs.ext4 -F -q -b 4096 -L root -E offset=" +
		itoa(l.RootStart) + " -d " + rootfs + " " + imgPath + " " + itoa(l.RootBytes/4096)
	if !contains(cmds, wantMkfs) {
		t.Errorf("missing mkfs.ext4 command %q in:\n%s", wantMkfs, joined)
	}

	// 3. mkfs.vfat with sector offset.
	wantVfat := "mkfs.vfat --offset " + itoa(l.ESPStart/SectorSize) +
		" -F 32 -n ESP " + imgPath + " " + itoa(l.ESPBytes/1024)
	if !contains(cmds, wantVfat) {
		t.Errorf("missing mkfs.vfat command %q in:\n%s", wantVfat, joined)
	}

	// 4. mtools: directories before files, parents before children.
	mmdEFI := indexOf(cmds, "mmd")
	if mmdEFI < 0 {
		t.Fatalf("no mmd calls in:\n%s", joined)
	}
	joinedMmd := ""
	for _, c := range fake.Calls {
		if c.Name == "mmd" {
			joinedMmd += c.Args[len(c.Args)-1] + "\n"
		}
	}
	if strings.Index(joinedMmd, "::/EFI\n") > strings.Index(joinedMmd, "::/EFI/BOOT\n") {
		t.Errorf("mmd created /EFI/BOOT before /EFI:\n%s", joinedMmd)
	}
	if !strings.Contains(joinedMmd, "::/loader/entries") {
		t.Errorf("mmd missing /loader/entries:\n%s", joinedMmd)
	}

	// mcopy must reference the image with the byte offset and set
	// MTOOLS_SKIP_CHECK.
	mcopySeen := 0
	for _, c := range fake.Calls {
		if c.Name != "mcopy" {
			continue
		}
		mcopySeen++
		wantImg := imgPath + "@@" + itoa(l.ESPStart)
		if c.Args[1] != "-i" || c.Args[2] != wantImg {
			t.Errorf("mcopy args = %v, want -o -i %s <src> <target>", c.Args, wantImg)
		}
		if len(c.Env) != 1 || c.Env[0] != "MTOOLS_SKIP_CHECK=1" {
			t.Errorf("mcopy env = %v", c.Env)
		}
	}
	if mcopySeen != 3 {
		t.Errorf("mcopy calls = %d, want 3", mcopySeen)
	}

	// 5. qemu-img convert last.
	last := fake.Calls[len(fake.Calls)-1]
	if last.Name != "qemu-img" || strings.Join(last.Args, " ") !=
		"convert -f raw -O qcow2 "+imgPath+" "+qcow2Path {
		t.Errorf("last command = %s %v, want qemu-img convert", last.Name, last.Args)
	}
}

func TestBuilderFakeroot(t *testing.T) {
	tmp := t.TempDir()
	fake := &runner.Fake{}
	b := &Builder{R: fake}
	l := testLayout(t)
	rootfs := filepath.Join(tmp, "rootfs")
	if err := os.MkdirAll(rootfs, 0o755); err != nil {
		t.Fatal(err)
	}
	err := b.Build(context.Background(), ImageSpec{
		Path:          filepath.Join(tmp, "disk.img"),
		Layout:        l,
		RootfsDir:     rootfs,
		FakerootState: filepath.Join(tmp, "fk.state"),
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	found := false
	for _, c := range fake.Calls {
		if c.Name == "fakeroot" {
			found = true
			if c.Args[0] != "-i" || c.Args[2] != "mkfs.ext4" {
				t.Errorf("unexpected fakeroot args: %v", c.Args)
			}
		}
	}
	if !found {
		t.Error("expected mkfs.ext4 to be wrapped in fakeroot")
	}
}

func TestBuilderErrorPropagates(t *testing.T) {
	tmp := t.TempDir()
	l := testLayout(t)
	imgPath := filepath.Join(tmp, "disk.img")
	sfdiskCmd := runner.Command{Name: "sfdisk", Args: []string{imgPath}}.String()
	fake := &runner.Fake{Errors: map[string]error{
		sfdiskCmd: errTest,
	}}
	b := &Builder{R: fake}
	err := b.Build(context.Background(), ImageSpec{
		Path:      imgPath,
		Layout:    l,
		RootfsDir: tmp,
	})
	if err == nil {
		t.Fatal("expected error when sfdisk fails")
	}
	// The partial image must be removed so a failed build never leaves a
	// bootable-looking artifact behind.
	if _, statErr := os.Stat(imgPath); !os.IsNotExist(statErr) {
		t.Errorf("partial image should be removed on failure, stat err = %v", statErr)
	}
	// No further commands should run after the failure.
	for _, c := range fake.Calls[1:] {
		if c.Name == "mkfs.ext4" || c.Name == "mkfs.vfat" {
			t.Errorf("command %s ran despite sfdisk failure", c.Name)
		}
	}
}

var errTest = errorString("test error")

type errorString string

func (e errorString) Error() string { return string(e) }

func contains(cmds []string, want string) bool {
	return indexOf(cmds, want) >= 0
}

func indexOf(cmds []string, want string) int {
	for i, c := range cmds {
		if c == want || strings.HasPrefix(c, want) {
			return i
		}
	}
	return -1
}

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}
