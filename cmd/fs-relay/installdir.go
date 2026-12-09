package main

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// installPaths finds the program that was started from its argv[0]. A name
// with no slash is looked up on PATH, as the shell did. It returns the
// absolute path as invoked (what to tell the user to run) and that path with
// symbolic links followed (the file to replace), so a link keeps pointing at
// the updated binary instead of being overwritten by a plain file.
func installPaths(argv0 string) (invoked, target string, err error) {
	invoked = argv0
	if !strings.Contains(invoked, "/") {
		invoked, err = exec.LookPath(invoked)
		if err != nil {
			return "", "", fmt.Errorf("update: cannot find %s: %w", argv0, err)
		}
	}
	invoked, err = filepath.Abs(invoked)
	if err != nil {
		return "", "", fmt.Errorf("update: %w", err)
	}
	target, err = filepath.EvalSymlinks(invoked)
	if err != nil {
		return "", "", fmt.Errorf("update: %w", err)
	}
	return invoked, target, nil
}

// checkInstallDirWritable fails before anything is downloaded when this user
// cannot replace files in dir. It never runs sudo; it tells the user what to
// type. command is the path the user started.
func checkInstallDirWritable(dir, command string) error {
	err := unix.Access(dir, unix.W_OK)
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
		return fmt.Errorf("cannot write %s; rerun with: sudo %s update", dir, command)
	}
	return fmt.Errorf("cannot write %s: %w", dir, err)
}
