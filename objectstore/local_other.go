//go:build !unix

package objectstore

import (
	"os"
	"path/filepath"
)

// renameBetween renames the file temp in the root from to base in the directory dir of the root to. Without
// renameat, it renames by path after checking that dir is a directory inside to; a symbolic link replacing dir
// in between could redirect the rename.
func renameBetween(from *os.Root, temp string, to *os.Root, dir, base string) error {
	stat, err := to.Stat(dir)
	if err != nil {
		return err
	}
	if !stat.IsDir() {
		return &os.PathError{Op: "rename", Path: dir, Err: os.ErrInvalid}
	}
	return os.Rename(filepath.Join(from.Name(), temp), filepath.Join(to.Name(), dir, base))
}
