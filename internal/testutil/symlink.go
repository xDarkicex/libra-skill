// Package testutil provides filesystem fixtures for tests.
package testutil

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"testing"
)

func Symlink(t *testing.T, target, link string) error {
	t.Helper()
	err := os.Symlink(target, link)
	// ERROR_PRIVILEGE_NOT_HELD on Windows without Developer Mode.
	if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
		t.Skipf("symlink privilege unavailable: %v", err)
	}
	return err
}
