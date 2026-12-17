//go:build !linux && !darwin

package ctl

import "os"

func renameBackupNoReplace(source, destination string) error {
	return os.Link(source, destination)
}
