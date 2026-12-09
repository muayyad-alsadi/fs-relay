package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBindInstallPaths(t *testing.T) {
	dir := realTempDir(t)
	bin := filepath.Join(dir, "fs-relay-bind")
	link := filepath.Join(dir, "link-to-bind")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Chdir(dir)

	tests := []struct {
		name, argv0, wantInvoked, wantTarget, wantErr string
	}{
		{"absolute", bin, bin, bin, ""},
		{"name on PATH", "fs-relay-bind", bin, bin, ""},
		{"symlink followed", link, link, bin, ""},
		{"not on PATH", "no-such-bind", "", "", "cannot find"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv, tgt, err := installPaths(tc.argv0)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if inv != tc.wantInvoked || tgt != tc.wantTarget {
				t.Fatalf("got (%s, %s), want (%s, %s)", inv, tgt, tc.wantInvoked, tc.wantTarget)
			}
		})
	}
}

func TestBindUpdateReadOnlyDirAsksForSudo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("directory permission bits do not apply to root")
	}
	dir := realTempDir(t)
	bin := filepath.Join(dir, "fs-relay-bind")
	if err := os.WriteFile(bin, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	saved := os.Args
	os.Args = []string{bin}
	t.Cleanup(func() { os.Args = saved })

	want := "cannot write " + dir + "; rerun with: sudo " + bin + " update"
	if err := runBindUpdate(); err == nil || err.Error() != want {
		t.Fatalf("runBindUpdate err = %v, want %q", err, want)
	}

	// Direct config: no network client is needed because the check comes first.
	cfg := bindUpdateConfig{CurrentVersion: "v0.1.2", APIBase: "http://127.0.0.1:1", ExePath: bin, Stdout: &bytes.Buffer{}}
	want = "cannot write " + dir + "; rerun with: sudo " + bin + " update"
	if err := runBindSelfUpdate(context.Background(), cfg); err == nil || err.Error() != want {
		t.Fatalf("runBindSelfUpdate err = %v, want %q", err, want)
	}
}

// realTempDir returns t.TempDir with symlinks resolved. On macOS the temp
// directory is under /var, a link to /private/var, and installPaths reports
// the resolved directory.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
