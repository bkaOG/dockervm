// Command dockervm-init is the static PID 1 injected into generated VM images.
// It reads /dockervm/config.json and runs the image's entrypoint/cmd as a
// child process, forwarding signals and reaping zombies. Implementation is
// in progress; see docs/design.md.
package main

import "fmt"

var version = "dev"

func main() {
	fmt.Printf("dockervm-init %s (scaffold)\n", version)
}
