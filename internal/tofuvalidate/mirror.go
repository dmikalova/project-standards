package tofuvalidate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// dataDir is where tofu keeps the providers and the modules of a stack. It
// stays in the mirror between runs.
const dataDir = ".terraform"

// secretSuffix is the end of the name of every SOPS file.
const secretSuffix = ".sops.json"

// syncMirror makes mirror hold exactly files of root, with a plaintext
// stand-in for each SOPS file. It returns the paths of the stand-ins.
func syncMirror(root, mirror string, files []string) (secrets []string, err error) {
	if err := os.MkdirAll(mirror, 0o700); err != nil {
		return nil, err
	}
	if err := clearMirror(mirror); err != nil {
		return nil, err
	}
	for _, name := range files {
		src, dst := filepath.Join(root, name), filepath.Join(mirror, name)
		info, err := os.Lstat(src)
		if errors.Is(err, fs.ErrNotExist) {
			continue // Deleted in the worktree, but still in the index.
		}
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			continue // A submodule.
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return nil, err
		}
		if err := copyFile(src, dst, info); err != nil {
			return nil, err
		}
		if strings.HasSuffix(name, secretSuffix) {
			secrets = append(secrets, dst)
		}
	}
	return secrets, nil
}

// clearMirror removes every file outside the data directories.
func clearMirror(mirror string) error {
	return filepath.WalkDir(mirror, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == dataDir:
			return fs.SkipDir
		case d.IsDir():
			return nil
		}
		return os.Remove(path)
	})
}

// copyFile copies a file or a symbolic link. It writes the stand-in of a SOPS
// file, never the file itself.
func copyFile(src, dst string, info fs.FileInfo) error {
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if strings.HasSuffix(src, secretSuffix) {
		if data, err = standIn(data); err != nil {
			return fmt.Errorf("%s: %w", src, err)
		}
	}
	return os.WriteFile(dst, data, 0o600)
}
