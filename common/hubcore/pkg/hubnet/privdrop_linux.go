//go:build linux

package hubnet

import (
	"log"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func dropPrivilegesIfRoot(targetUser string, defaultUID, defaultGID int, chownDirs ...string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("HUB_KEEP_ROOT")), "true") || os.Getenv("HUB_KEEP_ROOT") == "1" {
		return nil
	}

	uid := defaultUID
	gid := defaultGID
	homeDir := "/home/" + targetUser

	if u, err := user.Lookup(targetUser); err == nil {
		if parsedUID, err := strconv.Atoi(u.Uid); err == nil {
			uid = parsedUID
		}
		if parsedGID, err := strconv.Atoi(u.Gid); err == nil {
			gid = parsedGID
		}
		if u.HomeDir != "" {
			homeDir = u.HomeDir
		}
	}
	if envUID := strings.TrimSpace(os.Getenv("PUID")); envUID != "" {
		if n, err := strconv.Atoi(envUID); err == nil && n > 0 {
			uid = n
		}
	}
	if envGID := strings.TrimSpace(os.Getenv("PGID")); envGID != "" {
		if n, err := strconv.Atoi(envGID); err == nil && n > 0 {
			gid = n
		}
	}

	// Self-heal ownership of container-owned runtime directories (never touches /certs)
	for _, dir := range chownDirs {
		if dir == "" {
			continue
		}
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			_ = os.Lchown(p, uid, gid)
			return nil
		})
	}

	_ = syscall.Setgroups([]int{gid})
	if err := syscall.Setgid(gid); err != nil {
		log.Printf("[Bootstrap] Warning: setgid(%d) failed: %v", gid, err)
		return nil
	}
	if err := syscall.Setuid(uid); err != nil {
		log.Printf("[Bootstrap] Warning: setuid(%d) failed: %v", uid, err)
		return nil
	}

	_ = os.Setenv("HOME", homeDir)
	_ = os.Setenv("USER", targetUser)
	_ = os.Setenv("LOGNAME", targetUser)
	log.Printf("[Bootstrap] Privileges dropped cleanly to %s (%d:%d) in pure Go", targetUser, uid, gid)
	return nil
}
