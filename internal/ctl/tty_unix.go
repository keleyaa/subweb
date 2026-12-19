//go:build linux || darwin

package ctl

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func terminalOutput(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	conn, err := file.SyscallConn()
	if err != nil {
		return false
	}
	var terminal bool
	err = conn.Control(func(fd uintptr) {
		_, termiosErr := unix.IoctlGetTermios(int(fd), terminalIoctl)
		terminal = termiosErr == nil
	})
	return err == nil && terminal
}
