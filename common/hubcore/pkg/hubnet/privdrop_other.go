//go:build !linux

package hubnet

func dropPrivilegesIfRoot(targetUser string, defaultUID, defaultGID int, chownDirs ...string) error {
	return nil
}
