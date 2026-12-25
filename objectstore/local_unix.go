//go:build unix

package objectstore

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// renameBetween renames the file temp in the root from to base in the directory dir of the root to. The
// directories are opened through their roots, and base is a single name, so the rename can't leave them: a
// symbolic link named base is replaced, not followed.
func renameBetween(from *os.Root, temp string, to *os.Root, dir, base string) error {
	src, err := from.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := to.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = dst.Close() }()
	if err := unix.Renameat(int(src.Fd()), temp, int(dst.Fd()), base); err != nil {
		return &os.LinkError{Op: "renameat", Old: temp, New: filepath.Join(dir, base), Err: err}
	}
	return nil
}
