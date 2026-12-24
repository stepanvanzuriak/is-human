// Package fileutil holds file helpers shared by the other packages.
package fileutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Retry repeats a file operation that Windows refuses while another program,
// such as a virus scanner, has the file open. Elsewhere it runs it once.
func Retry(op func() error) error {
	err := op()
	for i := 0; i < 40 && runtime.GOOS == "windows" && err != nil && !errors.Is(err, fs.ErrNotExist); i++ {
		time.Sleep(25 * time.Millisecond)
		err = op()
	}
	return err
}

// WriteAtomic replaces a file in one step, so readers never see half of it.
func WriteAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := Retry(func() error { return os.Rename(tmp, path) }); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// CopySelf installs the running program at path.
func CopySelf(path string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if a, err := os.Stat(self); err == nil {
		if b, err := os.Stat(path); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return WriteAtomic(path, data, 0o755)
}
