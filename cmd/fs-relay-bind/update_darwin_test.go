package main

import "testing"

// buildBindReleaseArchive packs body as the macOS release asset, a zip.
func buildBindReleaseArchive(t *testing.T, body []byte) []byte {
	t.Helper()
	return buildBindZip(t, []bindZipEntry{{name: "fs-relay-bind", mode: 0o755, body: string(body)}})
}
