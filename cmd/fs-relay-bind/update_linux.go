package main

import "runtime"

// bindAssetName returns the release asset this Linux build installs.
func bindAssetName() string {
	return "fs-relay-linux-" + runtime.GOARCH + ".tar.gz"
}

// extractBindArchive returns the fs-relay-bind binary from the release archive.
func extractBindArchive(archive []byte) ([]byte, error) {
	return extractBindBinary(archive)
}
