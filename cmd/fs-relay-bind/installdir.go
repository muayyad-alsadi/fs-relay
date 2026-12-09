package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	invoked, err = physicalAbs(invoked)
	if err != nil {
		return "", "", fmt.Errorf("update: %w", err)
	}
	target, err = filepath.EvalSymlinks(invoked)
	if err != nil {
		return "", "", fmt.Errorf("update: %w", err)
	}
	return invoked, target, nil
}

// physicalAbs makes p absolute. It keeps a ".." component as written,
// because folding "link/.." away lexically would skip a directory link that
// the kernel follows when the user runs the same path.
func physicalAbs(p string) (string, error) {
	if !filepath.IsAbs(p) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		p = wd + string(filepath.Separator) + p
	}
	if slices.Contains(strings.Split(p, string(filepath.Separator)), "..") {
		return p, nil
	}
	return filepath.Clean(p), nil
}

// shellQuote returns s as one shell word, so a path with a space or a quote
// can be pasted after sudo as it is printed.
func shellQuote(s string) string {
	safe := s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./+:@%=,") == ""
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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
		return fmt.Errorf("cannot write %s; rerun with: sudo %s update", dir, shellQuote(command))
	}
	return fmt.Errorf("cannot write %s: %w", dir, err)
}
