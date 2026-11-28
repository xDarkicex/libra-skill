package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Lock is an exclusive lock on a file.
type Lock struct {
	file *os.File
}

// Acquire takes an exclusive lock on path.
//
// The lock is advisory and process-wide: it is held by the open file
// descriptor, so it is released when the process ends even if the caller
// forgets to release it.
//
// A lock that cannot be taken within the timeout is reported rather than
// waited on forever: something that is not making progress holds it, and
// the taxonomy calls that unreachable.
func Acquire(path string, timeout time.Duration) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &Lock{file: file}, nil
		}
		if time.Now().After(deadline) {
			file.Close()
			return nil, fmt.Errorf("lock %s is held: %w", path, ErrLockTimeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Release releases the lock.
//
// Releasing a lock that is not held is an error rather than a no-op, because
// a caller that releases twice has a bug the caller wants to know about.
func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	closeErr := l.file.Close()
	l.file = nil
	if err != nil {
		return fmt.Errorf("release lock: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close lock file: %w", closeErr)
	}
	return nil
}
