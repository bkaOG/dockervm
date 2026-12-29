# dockervm

Turn any Dockerfile (or existing Docker image) into a tiny, bootable VM image with a
configurable disk size — runnable on KVM, in Nomad, and on Proxmox.

## Vision

Containers and VMs are usually an either/or choice. `dockervm` gives you both: keep the
Docker workflow you already have (Dockerfiles, images, registries) and get a real
hardware-virtualized machine out of it:

- **Strong isolation** — every workload gets its own kernel, unlike shared-kernel containers.
- **Tiny** — no distribution userland is added; the VM contains exactly your image's
  root filesystem plus a small static init. Boot in well under a second with direct
  kernel boot.
- **Configurable disk size** — pick the virtual disk size at build time (e.g. `512M`,
  `2G`, `10G`); the root filesystem is created to match.
- **Portable artifacts** — plain `raw`/`qcow2` disk images plus a kernel. Run them on
  local QEMU/KVM, schedule them with Nomad, or import them into Proxmox.

## How it works (summary)

```
Dockerfile / image
      │  docker build|pull, docker export, docker inspect
      ▼
root filesystem + image config (entrypoint, cmd, env)
      │  inject static "dockervm-init" (PID 1) + /dockervm/config.json
      ▼
bootable disk image (GPT):
      ├── ESP (FAT32): systemd-boot + kernel (+ optional initramfs)
      └── root (ext4): your image's rootfs, sized via --disk-size
      │
      ├── raw  ──► local QEMU/KVM, Nomad (raw_exec + qemu)
      └── qcow2 ─► Proxmox (qm importdisk), Nomad
```

See [docs/design.md](docs/design.md) for the full architecture, disk layout, and the
exact host tooling used at each stage.

## Quickstart (planned CLI)

```sh
# Build a VM image from a Dockerfile, 2G virtual disk, raw + qcow2 output
dockervm build -f Dockerfile -o out/myapp --disk-size 2G --format both

# Or from an existing image
dockervm build --image nginx:alpine -o out/nginx --disk-size 512M

# Boot it locally on KVM
dockervm run out/nginx

# Generate a Nomad job that runs the VM
dockervm nomad out/nginx --artifact-url https://example.com/images/nginx/disk.img > nginx.nomad.hcl

# Generate a Proxmox import script
dockervm proxmox out/nginx --vmid 100 --storage local-lvm > import-proxmox.sh
```

## Host requirements

The build host needs (mostly standard virtualization tooling):

| Tool | Purpose |
|---|---|
| Go ≥ 1.22 | build `dockervm` and `dockervm-init` |
| Docker (or podman) | build/pull images, export rootfs |
| util-linux (`sfdisk`) | GPT partitioning of the image file |
| e2fsprogs (`mkfs.ext4`) | root filesystem, populated without root via `-d` |
| dosfstools (`mkfs.vfat`) | EFI system partition |
| mtools (`mcopy`, `mmd`) | copy boot files into the ESP without mounting |
| qemu-img | raw → qcow2 conversion |
| QEMU + KVM, OVMF | local test runs (`dockervm run`) |
| systemd-boot (`systemd-bootx64.efi`) | UEFI bootloader placed on the ESP |
| a kernel with virtio + ext4 built in | e.g. distro cloud/KVM kernels; or supply an initramfs |

All image construction happens on a plain file — **no root, no loop devices, no
mounts required** on the build host.

## Status

Early scaffolding. The design is in [docs/design.md](docs/design.md); implementation
is landing incrementally via pull requests.

## License

TBD
