// Package testutil provides helpers shared by tests across packages.
package testutil

import (
	"encoding/binary"
	"os"
	"testing"
)

// WriteTestELF writes a minimal x86-64 ELF64 header with a single program
// header of the given type (e.g. 1 = PT_LOAD for "static", 3 = PT_INTERP for
// "dynamic"), enough for debug/elf to parse.
func WriteTestELF(t *testing.T, path string, progType uint32) {
	t.Helper()
	WriteTestELFMachine(t, path, progType, 62) // EM_X86_64
}

// WriteTestELFMachine is WriteTestELF with an explicit ELF e_machine value
// (62 = x86-64, 183 = aarch64).
func WriteTestELFMachine(t *testing.T, path string, progType uint32, machine uint16) {
	t.Helper()
	buf := make([]byte, 64+56)
	copy(buf[0:4], []byte{0x7f, 'E', 'L', 'F'})
	buf[4] = 2 // EI_CLASS: 64-bit
	buf[5] = 1 // EI_DATA: little endian
	buf[6] = 1 // EI_VERSION
	le := binary.LittleEndian
	le.PutUint16(buf[16:18], 2)       // e_type: EXEC
	le.PutUint16(buf[18:20], machine) // e_machine
	le.PutUint32(buf[20:24], 1)       // e_version
	le.PutUint64(buf[32:40], 64)      // e_phoff
	le.PutUint16(buf[52:54], 64)      // e_ehsize
	le.PutUint16(buf[54:56], 56)      // e_phentsize
	le.PutUint16(buf[56:58], 1)       // e_phnum
	le.PutUint32(buf[64:68], progType)
	if err := os.WriteFile(path, buf, 0o755); err != nil {
		t.Fatal(err)
	}
}
