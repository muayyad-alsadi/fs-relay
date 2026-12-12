package main

import (
	"context"
	"testing"
)

// BenchmarkRawRead reads one window of a file through /raw, as a mount
// does for a large read.
func BenchmarkRawRead(b *testing.B) {
	raw, file := rawFile(b)
	body := rawWriteWindow(b, raw, file.Fh)
	got := make([]byte, len(body))
	b.SetBytes(int64(len(body)))
	ctx := context.Background()
	for b.Loop() {
		if _, err := raw.ReadInto(ctx, file.Attr.Ino, 0, 0, got); err != nil {
			b.Fatal(err)
		}
	}
}
