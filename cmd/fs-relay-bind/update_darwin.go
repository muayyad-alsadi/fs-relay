package main

// bindAssetName returns the release asset a Mac installs. One universal zip
// holds the client for both arm64 and amd64.
func bindAssetName() string {
	return "fs-relay-macos-universal.zip"
}

// extractBindArchive returns the fs-relay-bind binary from the release archive.
func extractBindArchive(archive []byte) ([]byte, error) {
	return extractBindBinaryZip(archive)
}
