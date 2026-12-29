// Command dockervm turns Docker images into tiny bootable VM images for KVM,
// Nomad, and Proxmox. See docs/design.md for the architecture.
package main

import (
	"fmt"
	"os"
)

var version = "dev"

func main() {
	fmt.Printf("dockervm %s — Dockerfile → tiny VM image (scaffold; implementation in progress)\n", version)
	fmt.Println("see docs/design.md and README.md")
	os.Exit(0)
}
