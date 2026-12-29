# dockervm design

## Goals

1. Input: any `Dockerfile` or existing Docker image reference.
2. Output: a tiny bootable VM image with a **configurable virtual disk size**.
3. Targets:
   - local QEMU/KVM (`dockervm run`),
   - **Nomad** (scheduling VMs as tasks),
   - **Proxmox VE** (import as a real VM).
4. Builds must run **without root** on the build host (no mounts, no loop devices).

Non-goals (for now): running Docker *inside* the VM, live migration, GPU passthrough,
Windows images, daemonless image builds (skopeo/umoci support is a possible later addition).

## Pipeline

```
┌──────────────┐   docker build / pull    ┌───────────────┐
│ Dockerfile   │ ───────────────────────► │ Docker image  │
│ or image ref │                          └──────┬────────┘
└──────────────┘                                 │
                          ┌──────────────────────┴─────────────────┐
                          │ docker export (rootfs tar)             │ docker inspect
                          │                                        │ (entrypoint/cmd/env/workdir/user)
                          ▼                                        ▼
                  ┌───────────────┐                      ┌──────────────────┐
                  │ rootfs dir    │ ◄── inject ───────── │ /dockervm/       │
                  │               │   dockervm-init      │ config.json      │
                  │               │   (static PID 1)     │ dockervm-init    │
                  └───────┬───────┘                      └──────────────────┘
                          │ mkfs.ext4 -d <rootfs> -E offset=... (no root needed)
                          ▼
┌──────────────────────────────────────────────────────────────┐
│ disk.img (raw, sparse)             total size = --disk-size  │
│ ┌────────────┬─────────────────────────────────────────────┐ │
│ │ GPT header │ ESP (FAT32, default 128 MiB)                │ │
│ │ 1 MiB      │  EFI/BOOT/BOOTX64.EFI   (systemd-boot)      │ │
│ │            │  vmlinuz                 (kernel)           │ │
│ │            │  initramfs.img           (optional)         │ │
│ │            │  loader/loader.conf, loader/entries/*.conf  │ │
│ ├────────────┼─────────────────────────────────────────────┤ │
│ │            │ root (ext4) = rest of disk                  │ │
│ │            │  your image's rootfs + /dockervm/*          │ │
│ └────────────┴─────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────────────┘
                          │ qemu-img convert -O qcow2 (optional)
                          ▼
              disk.img (raw)  +  disk.qcow2  +  vmlinuz  +  build-manifest.json
```

## Disk layout

- Sector size 512, all partitions 1 MiB-aligned, GPT.
- Partition 1: EFI System Partition (type GUID `C12A7328-F81F-11D2-BA4B-00A0C93EC93B`),
  default 128 MiB (`--esp-size`).
- Partition 2: Linux filesystem (type GUID `0FC63DAF-8483-4772-8E79-3D69D8477DE4`),
  fills the remainder of the `--disk-size` disk.
- Both partition UUIDs are fixed at build time and recorded in the manifest; the kernel
  cmdline uses `root=PARTUUID=<uuid>` so the image boots regardless of whether the disk
  appears as `/dev/vda`, `/dev/sda`, etc. (virtio-blk, virtio-scsi, AHCI).

## Boot chain

1. UEFI firmware (OVMF) loads `EFI/BOOT/BOOTX64.EFI` — the UEFI *fallback path*, so no
   NVRAM/efibootmgr setup is needed on any target (QEMU, Nomad host, Proxmox).
2. systemd-boot reads `loader/entries/dockervm.conf` and boots the kernel with:

   ```
   root=PARTUUID=<uuid> rootfstype=ext4 rw rootwait init=/dockervm-init console=ttyS0
   ```

3. `dockervm-init` (static Go binary, PID 1 inside the VM):
   - mounts `/proc`, `/sys`, `/dev` (devtmpfs), `/tmp`, `/run`,
   - sets the hostname and a minimal `/etc/hosts`,
   - configures the guest NIC with the injected busybox: loopback up, first
     non-lo interface up, then DHCP (`udhcpc` in the background, lease applied
     by `/etc/udhcpc/dockervm.script`) or a static address/gateway/DNS,
   - reads `/dockervm/config.json` (entrypoint, cmd, env, workdir, user,
     network, restart policy — captured from the Docker image config and
     build flags at build time),
   - starts the workload as a child process, forwards signals, reaps zombies
     (tini-style), and restarts it according to the restart policy
     (`always` / `on-failure` / `no`, exponential backoff capped at 30s,
     optional retry cap). A shutdown signal stops the restart loop.
   - powers the VM off when the workload exits for good.

   Kernel cmdline overrides (`dockervm.net=`, `dockervm.ip=`, `dockervm.gw=`,
   `dockervm.dns=`, `dockervm.hostname=`, `dockervm.shell=1`) take precedence
   over the baked-in config. `dockervm.shell=1` starts an interactive busybox
   shell with a controlling TTY instead of the workload.

   Kernel requirement: `virtio_pci`, `virtio_blk` (or the storage driver of
   the target), `virtio_net`, and `ext4` **built into the kernel**, or an
   initramfs providing them (`--initramfs` flag; systemd-boot passes it as
   `initrd`).

   Direct kernel boot (QEMU `-kernel/-initrd/-append`, no OVMF needed) is supported by
   `dockervm run` for fast local iteration and by Nomad job generation.

## Why not root on the build host

Every mutation happens on a regular file:

| Step | Tool | Rootless mechanism |
|---|---|---|
| create sparse raw disk | Go `truncate` | plain file |
| partition GPT | `sfdisk disk.img` | operates on files |
| rootfs ext4 | `mkfs.ext4 -E offset=<bytes> -d <dir> disk.img <blocks>` | `offset=` + `-d` populate |
| ESP FAT32 | `mkfs.vfat --offset <sector> disk.img <blocks>` | `--offset` |
| ESP files | `mcopy -i disk.img@@<bytes> ...` | mtools offset syntax |
| qcow2 | `qemu-img convert` | plain file |

## Targets

### Local QEMU/KVM

`dockervm run out/` builds a `qemu-system-x86_64` invocation:
`-machine q35,accel=kvm -cpu host -m <mem> -smp <n> -drive file=disk.img,format=raw,if=virtio
-netdev bridge,id=net0,br=<bridge> -device virtio-net-pci,netdev=net0 -nographic`,
booting either via OVMF (`--firmware`) or direct kernel boot (default, fastest).
Networking is **LAN bridge only**: the VM is attached to a host bridge via
qemu-bridge-helper and gets a real LAN IP (guest DHCP or static). The host
needs an existing bridge and permission for qemu-bridge-helper to create tap
devices. `--net none` disables networking; `--shell` boots into a busybox
shell.

### Nomad

`dockervm nomad` generates a job using the built-in `raw_exec` driver (no plugin
required; needs `driver.raw_exec.enabled = true` on clients) that downloads the image
via an `artifact` stanza and execs QEMU with the same argument construction as
`dockervm run`, including bridge networking. Static per-deployment IPs are
injected as kernel cmdline overrides (`--vm-ip/--vm-gateway/--vm-dns`, requires
`--kernel-url` for direct kernel boot); otherwise the guest uses DHCP. Service
discovery uses the VM's LAN IP directly.

### Proxmox VE

`dockervm proxmox` generates an idempotent import script:
`qm create` (q35, OVMF, virtio-scsi-single, serial console) → `qm importdisk` with the
qcow2/raw image → attach as scsi0 → add efidisk → `qm start`. Because the kernel cmdline
uses `root=PARTUUID`, the disk controller choice on Proxmox does not affect booting.
The VM attaches to a bridge (`--bridge`, default `vmbr0`) and configures its LAN IP
inside the guest via DHCP or the static address baked into the image.

## Repository layout

```
cmd/dockervm/        CLI: build, run, nomad, proxmox
cmd/dockervm-init/   static PID-1 init injected into the VM
internal/
  build/             end-to-end pipeline orchestration
  busybox/           static busybox detection + injection (shell, udhcpc script)
  size/              human-readable size parsing (512M, 2G, ...)
  disk/              partition layout math + image construction (sfdisk/mkfs/mtools)
  runner/            external command execution (real + recording mock for tests)
  docker/            build/pull/export/inspect via the docker CLI
  boot/              ESP population, systemd-boot entries, kernel detection
  initconfig/        /dockervm/config.json schema
  manifest/          build-manifest.json schema
  qemu/              QEMU argv construction
  nomad/             Nomad job generation
  proxmox/           Proxmox import script generation
```

Zero external Go module dependencies (stdlib only). All external tool
invocations go through `internal/runner`, which is why the whole pipeline is
unit-testable without Docker/QEMU installed.

## Rootfs extraction and file ownership

`docker export` produces a tar of the flattened container filesystem. The
pipeline unpacks it with the system `tar` in one of three modes
(`--extraction`):

- `root` — `tar --same-owner --numeric-owner` (when building as root);
- `fakeroot` — extraction under `fakeroot -s <state>`, then `mkfs.ext4 -d`
  under `fakeroot -i <state>` so the ownership recorded by fakeroot lands in
  the ext4 inodes (rootless, recommended);
- `plain` — no ownership preservation; every file belongs to the build user.
  The manifest records `ownershipPreserved: false` and a warning.

`auto` (default) picks root → fakeroot → plain based on what is available.

## Open questions / future work

- Daemonless builds (skopeo + umoci) for rootless/CI environments without a Docker daemon.
- Generating a minimal initramfs in pure Go (newc writer) so modular distro kernels work
  out of the box.
- Firmware-assisted secure boot / UKI packaging (single signed EFI binary per VM).
- virtio-fs instead of a block rootfs for faster builds and smaller images.
- ARM64 (aarch64) target support.
