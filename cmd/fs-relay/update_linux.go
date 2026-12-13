package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path/filepath"
)

// serverAssetName returns the release asset this Linux build installs.
func serverAssetName(cfg updateConfig) string {
	return fmt.Sprintf("fs-relay-%s-%s.tar.gz", cfg.GOOS, cfg.GOARCH)
}

// extractServerArchive returns the binaries in the release archive.
func extractServerArchive(archive []byte) (map[string][]byte, error) {
	return extractTarGzBinaries(archive)
}

func extractTarGzBinaries(tarGz []byte) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(tarGz))
	if err != nil {
		return nil, fmt.Errorf("update archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	bins := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("update archive: %w", err)
		}
		base := filepath.Base(hdr.Name)
		if base != "fs-relay" && base != "fs-relay-bind" {
			continue
		}
		b, err := readTarBinary(tr, hdr, base)
		if err != nil {
			return nil, err
		}
		bins[base] = b
	}
	if len(bins["fs-relay"]) == 0 {
		return nil, errors.New("update archive: missing fs-relay binary")
	}
	return bins, nil
}

func readTarBinary(tr *tar.Reader, hdr *tar.Header, base string) ([]byte, error) {
	if (hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA) || hdr.Size <= 0 || hdr.Size > maxReleaseAssetBytes {
		return nil, fmt.Errorf("update archive: invalid %s entry", base)
	}
	b := make([]byte, hdr.Size)
	if _, err := io.ReadFull(tr, b); err != nil {
		return nil, fmt.Errorf("update archive %s: %w", base, err)
	}
	return b, nil
}
