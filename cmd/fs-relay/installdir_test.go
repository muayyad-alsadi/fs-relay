package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestInstallPaths(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fs-relay")
	link := filepath.Join(dir, "link-to-relay")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	tests := []struct {
		name         string
		argv0        string
		wantInvoked  string
		wantTarget   string
		wantErrMatch string
	}{
		{"absolute", bin, bin, bin, ""},
		{"name on PATH", "fs-relay", bin, bin, ""},
		{"symlink followed", link, link, bin, ""},
		{"relative with slash", "./" + filepath.Base(bin), bin, bin, ""},
		{"not on PATH", "no-such-fs-relay", "", "", "cannot find"},
	}
	t.Chdir(dir)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv, tgt, err := installPaths(tc.argv0)
			if tc.wantErrMatch != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErrMatch) {
					t.Fatalf("err = %v, want %q", err, tc.wantErrMatch)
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

func TestSelfUpdateInstallDirPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("directory permission bits do not apply to root")
	}
	tarName := "fs-relay-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
	tarBytes, tarSum := makeReleaseTarGz(t, map[string][]byte{
		"fs-relay":      []byte("new-relay"),
		"fs-relay-bind": []byte("new-bind"),
	})
	tests := []struct {
		name     string
		mode     os.FileMode
		wantErr  string
		wantBody string
		wantHits bool
	}{
		{"writable", 0o755, "", "new-relay", true},
		{"read-only", 0o555, "cannot write DIR; rerun with: sudo BIN update", "old-relay", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			inner := newMockReleaseServer(t, tarName, tarBytes, "", tarSum+"  "+tarName+"\n")
			counter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				inner.Config.Handler.ServeHTTP(w, r)
			}))
			t.Cleanup(counter.Close)

			dir := t.TempDir()
			bin := filepath.Join(dir, "fs-relay")
			if err := os.WriteFile(bin, []byte("old-relay"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, tc.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

			var out bytes.Buffer
			cfg := updateConfig{CurrentVersion: "v0.1.2", APIBase: counter.URL, ExePath: bin, Command: bin, Client: counter.Client(), Stdout: &out}
			err := runSelfUpdate(context.Background(), cfg)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if want := strings.NewReplacer("DIR", dir, "BIN", bin).Replace(tc.wantErr); err == nil || err.Error() != want {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if (hits.Load() > 0) != tc.wantHits {
				t.Fatalf("network calls = %d, want calls: %v", hits.Load(), tc.wantHits)
			}
			if got, _ := os.ReadFile(bin); string(got) != tc.wantBody {
				t.Fatalf("binary = %q, want %q", got, tc.wantBody)
			}
		})
	}
}
