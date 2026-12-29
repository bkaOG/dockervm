package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// parseUser resolves "user", "user:group", "uid", or "uid:gid" to a
// credential. Names are looked up in /etc/passwd and /etc/group inside the
// VM image. Supplementary groups are not applied.
func parseUser(spec string) (*syscall.Credential, error) {
	parts := strings.SplitN(spec, ":", 2)
	uid, err := lookupID(parts[0], "/etc/passwd")
	if err != nil {
		return nil, err
	}
	gid := uid
	if len(parts) == 2 && parts[1] != "" {
		gid, err = lookupID(parts[1], "/etc/group")
		if err != nil {
			return nil, err
		}
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, nil
}

func lookupID(name, file string) (int, error) {
	if n, err := strconv.Atoi(name); err == nil {
		if n < 0 {
			return 0, fmt.Errorf("negative id %d", n)
		}
		return n, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return 0, fmt.Errorf("lookup %q: %w", name, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 3 && fields[0] == name {
			n, err := strconv.Atoi(fields[2])
			if err != nil {
				return 0, fmt.Errorf("lookup %q in %s: bad id %q", name, file, fields[2])
			}
			return n, nil
		}
	}
	return 0, fmt.Errorf("user or group %q not found in %s", name, file)
}
