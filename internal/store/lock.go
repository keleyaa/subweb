package store

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// LockDatabasePath coordinates database opens and replacements across processes.
// The lock file remains in place because removing it would let another process
// lock a different inode while the first lock is still held.
func LockDatabasePath(dbPath string, timeout time.Duration) (*os.File, error) {
	path := dbPath + ".lock"
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open database lock: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.New("database lock must be a regular file")
	}
	if err := waitDatabaseLock(fd, timeout, syscall.Flock); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock database: %w", err)
	}
	return file, nil
}

func waitDatabaseLock(fd int, timeout time.Duration, flock func(int, int) error) error {
	deadline := time.Now().Add(timeout)
	const immediateInterruptRetries = 3
	for attempt := 0; ; attempt++ {
		err := flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if err != syscall.EINTR && err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			return err
		}
		if timeout <= 0 && err == syscall.EINTR && attempt < immediateInterruptRetries {
			continue
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if err == syscall.EINTR {
				return fmt.Errorf("database lock interrupted before acquisition: %w", err)
			}
			return fmt.Errorf("database is in use or being restored: %w", err)
		}
		time.Sleep(min(remaining, 50*time.Millisecond))
	}
}
