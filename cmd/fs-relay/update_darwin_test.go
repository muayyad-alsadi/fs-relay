package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// makeReleaseArchive packs files as the macOS release asset, a zip, and
// returns its name, its bytes, and its SHA-256.
func makeReleaseArchive(t *testing.T, files map[string][]byte) (string, []byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err == nil {
			_, err = w.Write(data)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return "fs-relay-macos-universal.zip", buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestDarwinZipServerEntry(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string][]byte
		want    string // the bytes of fs-relay when the zip is accepted
		wantErr string // part of the error when the zip is refused
	}{
		{"no server", map[string][]byte{"fs-relay-bind": []byte("bind")}, "", "missing fs-relay"},
		{"other entries ignored", map[string][]byte{"fs-relay": []byte("srv"), "../evil": []byte("x")}, "srv", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, raw, _ := makeReleaseArchive(t, tt.files)
			bins, err := extractServerArchive(raw)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || string(bins["fs-relay"]) != tt.want || len(bins) != 1 {
				t.Fatalf("bins %v err %v", bins, err)
			}
		})
	}
}
