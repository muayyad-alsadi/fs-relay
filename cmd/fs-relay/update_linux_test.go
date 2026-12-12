package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"runtime"
	"testing"
)

// makeReleaseArchive packs files as this platform's release asset and
// returns its name, its bytes, and its SHA-256.
func makeReleaseArchive(t *testing.T, files map[string][]byte) (string, []byte, string) {
	t.Helper()
	raw, sum := makeReleaseTarGz(t, files)
	return "fs-relay-linux-" + runtime.GOARCH + ".tar.gz", raw, sum
}

func makeReleaseTarGz(t *testing.T, files map[string][]byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data))})
		_, _ = tw.Write(data)
	}
	_ = tw.Close()
	_ = gz.Close()
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}
