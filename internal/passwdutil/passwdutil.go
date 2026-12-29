// Package passwdutil manipulates /etc/passwd and /etc/shadow inside a VM
// rootfs.
package passwdutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EnsureUser makes sure /etc/passwd contains an entry for name with the
// given fields, appending it when missing. An existing entry is left
// untouched unless its shell is empty, in which case the shell is fixed up.
func EnsureUser(rootfs, name, passwd, uid, gid, gecos, home, shell string) error {
	path := filepath.Join(rootfs, "etc", "passwd")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		fields := strings.Split(line, ":")
		if len(fields) >= 7 && fields[0] == name {
			if fields[6] == "" && shell != "" {
				fields[6] = shell
				lines[i] = strings.Join(fields, ":")
				return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)
			}
			return nil
		}
	}
	entry := strings.Join([]string{name, passwd, uid, gid, gecos, home, shell}, ":") + "\n"
	content := string(data)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return os.WriteFile(path, []byte(content+entry), 0o644)
}

// SetShadowHash sets the password hash field for user in /etc/shadow,
// creating the file and the user entry when missing.
func SetShadowHash(rootfs, user, hash string) error {
	if hash == "" {
		return fmt.Errorf("empty hash for %s", user)
	}
	path := filepath.Join(rootfs, "etc", "shadow")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		fields := strings.Split(line, ":")
		if len(fields) >= 2 && fields[0] == user {
			fields[1] = hash
			lines[i] = strings.Join(fields, ":")
			return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o640)
		}
	}
	entry := fmt.Sprintf("%s:%s:19000:0:99999:7:::\n", user, hash)
	content := string(data)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return os.WriteFile(path, []byte(content+entry), 0o640)
}
