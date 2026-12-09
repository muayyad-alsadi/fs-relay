package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBindSubcommands(t *testing.T) {
	check := func(args []string, want string) {
		t.Helper()
		fs := flag.NewFlagSet("fs-relay-bind", flag.ContinueOnError)
		_ = fs.String("ns", "default", "")
		if err := fs.Parse(args); err != nil {
			t.Fatalf("Parse(%v): %v", args, err)
		}
		if got := bindSubcommand(fs); got != want {
			t.Fatalf("bindSubcommand(%v) = %q, want %q", args, got, want)
		}
	}
	check([]string{"update"}, "update")
	check([]string{"version"}, "version")
	check([]string{"help"}, "help")
	check([]string{"/tmp/mnt"}, "")
	check([]string{"-ns", "demo", "version"}, "")
}

func TestRunBindSelfUpdateClientOnly(t *testing.T) {
	wantBody := []byte("standalone-updated-bind-binary")
	archive := buildBindReleaseArchive(t, wantBody)
	sum := sha256.Sum256(archive)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	tarName := bindAssetName()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/muayyad-alsadi/fs-relay/releases/latest":
			_ = json.NewEncoder(w).Encode(bindRelease{
				TagName: "v0.2.0",
				Assets: []bindAsset{
					{Name: tarName, BrowserDownloadURL: srv.URL + "/" + tarName, Digest: digest},
				},
			})
		case "/" + tarName:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	bindBin := filepath.Join(dir, "fs-relay-bind")
	_ = os.WriteFile(bindBin, []byte("old-bind"), 0o700)

	var out bytes.Buffer
	err := runBindSelfUpdate(context.Background(), bindUpdateConfig{
		CurrentVersion: "v0.1.2",
		APIBase:        srv.URL,
		ExePath:        bindBin,
		Stdout:         &out,
		Client:         srv.Client(),
	})
	if err != nil {
		t.Fatalf("runBindSelfUpdate: %v", err)
	}
	got, _ := os.ReadFile(bindBin)
	if string(got) != string(wantBody) {
		t.Fatalf("bindBin = %q, want %q", got, wantBody)
	}
	if fi, err := os.Stat(bindBin); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 mode preserved, got %v (%v)", fi.Mode().Perm(), err)
	}
	if !strings.Contains(out.String(), "Updated fs-relay-bind v0.1.2 -> v0.2.0") {
		t.Fatalf("missing upgrade output in %q", out.String())
	}
}

// bindZipEntry describes one entry of a zip built by buildBindZip. When size
// is set, the body is that many zero bytes and body is ignored.
type bindZipEntry struct {
	name string
	mode fs.FileMode
	body string
	size int64
}

func buildBindZip(t *testing.T, entries []bindZipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		hdr.SetMode(e.mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("CreateHeader(%q): %v", e.name, err)
		}
		if err := writeBindZipBody(w, e); err != nil {
			t.Fatalf("write %q: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func writeBindZipBody(w io.Writer, e bindZipEntry) error {
	if e.size == 0 {
		_, err := io.WriteString(w, e.body)
		return err
	}
	zeros := make([]byte, 1<<20)
	for left := e.size; left > 0; {
		n := min(left, int64(len(zeros)))
		if _, err := w.Write(zeros[:n]); err != nil {
			return err
		}
		left -= n
	}
	return nil
}

func TestExtractBindBinaryZip(t *testing.T) {
	wantBody := "zip-bound-bind-binary"
	tests := []struct {
		name    string
		entries []bindZipEntry
		want    string
		wantErr bool
	}{
		{
			name:    "binary only",
			entries: []bindZipEntry{{name: "fs-relay-bind", mode: 0o755, body: wantBody}},
			want:    wantBody,
		},
		{
			name: "other files are ignored",
			entries: []bindZipEntry{
				{name: "README", mode: 0o644, body: "hello"},
				{name: "fs-relay-bind", mode: 0o755, body: wantBody},
			},
			want: wantBody,
		},
		{
			name:    "entry mode is not required to be 0755",
			entries: []bindZipEntry{{name: "fs-relay-bind", mode: 0o600, body: wantBody}},
			want:    wantBody,
		},
		{
			name:    "dotdot path rejected",
			entries: []bindZipEntry{{name: "../fs-relay-bind", mode: 0o755, body: wantBody}},
			wantErr: true,
		},
		{
			name:    "subdirectory path rejected",
			entries: []bindZipEntry{{name: "bin/fs-relay-bind", mode: 0o755, body: wantBody}},
			wantErr: true,
		},
		{
			name:    "directory entry rejected",
			entries: []bindZipEntry{{name: "fs-relay-bind/", mode: fs.ModeDir | 0o755}},
			wantErr: true,
		},
		{
			name:    "symlink rejected",
			entries: []bindZipEntry{{name: "fs-relay-bind", mode: fs.ModeSymlink | 0o777, body: "/etc/passwd"}},
			wantErr: true,
		},
		{
			name:    "oversized entry rejected",
			entries: []bindZipEntry{{name: "fs-relay-bind", mode: 0o755, size: bindUpdateMaxBytes + 1}},
			wantErr: true,
		},
		{
			name:    "zip without fs-relay-bind rejected",
			entries: []bindZipEntry{{name: "README", mode: 0o644, body: "hello"}},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := extractBindBinaryZip(buildBindZip(t, tc.entries))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("extractBindBinaryZip: want error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("extractBindBinaryZip: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("extractBindBinaryZip = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExtractBindBinaryZipRejectsNonZip(t *testing.T) {
	if _, err := extractBindBinaryZip([]byte("not a zip archive")); err == nil {
		t.Fatal("extractBindBinaryZip(non-zip): want error")
	}
}
