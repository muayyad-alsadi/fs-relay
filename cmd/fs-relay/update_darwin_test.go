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

func TestDarwinZipNeedsServer(t *testing.T) {
	_, raw, _ := makeReleaseArchive(t, map[string][]byte{"fs-relay-bind": []byte("bind")})
	if _, err := extractServerArchive(raw); err == nil || !strings.Contains(err.Error(), "missing fs-relay") {
		t.Fatalf("err %v", err)
	}
}

func TestDarwinZipIgnoresOtherEntries(t *testing.T) {
	_, raw, _ := makeReleaseArchive(t, map[string][]byte{"fs-relay": []byte("srv"), "../evil": []byte("x")})
	bins, err := extractServerArchive(raw)
	if err != nil || string(bins["fs-relay"]) != "srv" || len(bins) != 1 {
		t.Fatalf("bins %v err %v", bins, err)
	}
}
