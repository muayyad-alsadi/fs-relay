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

func TestInstallPathsDotDotFollowsLink(t *testing.T) {
	dir := realTempDir(t)
	for _, d := range []string{"A", "B/sub"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"A", "B"} {
		if err := os.WriteFile(filepath.Join(dir, d, "fs-relay-bind"), []byte(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "B", "sub"), filepath.Join(dir, "A", "link")); err != nil {
		t.Fatal(err)
	}
	argv0 := filepath.Join(dir, "A", "link") + "/../fs-relay-bind"
	inv, tgt, err := installPaths(argv0)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "B", "fs-relay-bind"); inv != argv0 || tgt != want {
		t.Fatalf("got (%s, %s), want (%s, %s)", inv, tgt, argv0, want)
	}
}

func TestShellQuote(t *testing.T) {
	tests := []struct{ in, want string }{
		{"/usr/local/bin/fs-relay-bind", "/usr/local/bin/fs-relay-bind"},
		{"/opt/relay tools/fs-relay-bind", "'/opt/relay tools/fs-relay-bind'"},
		{"/opt/it's/fs-relay-bind", `'/opt/it'\''s/fs-relay-bind'`},
		{"", "''"},
	}
	for _, tc := range tests {
		if got := shellQuote(tc.in); got != tc.want {
			t.Errorf("shellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
