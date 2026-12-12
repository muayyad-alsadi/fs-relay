package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// serverAssetName returns the release asset a Mac installs. One universal
// zip holds the server and the client for both arm64 and amd64.
func serverAssetName(updateConfig) string {
	return "fs-relay-macos-universal.zip"
}

// extractServerArchive returns fs-relay, and fs-relay-bind when present,
// from the zip. Other entries are ignored, so no path in the zip is used.
func extractServerArchive(archive []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("update archive: %w", err)
	}
	bins := map[string][]byte{}
	for _, f := range zr.File {
		if f.Name != "fs-relay" && f.Name != "fs-relay-bind" {
			continue
		}
		b, err := readZipBinary(f)
		if err != nil {
			return nil, err
		}
		bins[f.Name] = b
	}
	if len(bins["fs-relay"]) == 0 {
		return nil, errors.New("update archive: missing fs-relay binary")
	}
	return bins, nil
}

func readZipBinary(f *zip.File) ([]byte, error) {
	if !f.Mode().IsRegular() || f.UncompressedSize64 == 0 || f.UncompressedSize64 > maxReleaseAssetBytes {
		return nil, fmt.Errorf("update archive: invalid %s entry", f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("update archive %s: %w", f.Name, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxReleaseAssetBytes+1))
	if err != nil {
		return nil, fmt.Errorf("update archive %s: %w", f.Name, err)
	}
	if len(b) > maxReleaseAssetBytes {
		return nil, fmt.Errorf("update archive: %s too large", f.Name)
	}
	return b, nil
}
