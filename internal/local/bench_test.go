package local

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"fs-relay/internal/wire"
)

func BenchmarkLookup(b *testing.B) {
	dir := b.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "demo", "a", "b", "c", "d"), 0o755); err != nil {
		b.Fatal(err)
	}
	tr := New(dir)
	b.Cleanup(func() { tr.Close() })
	ctx := context.Background()
	names := []string{"a", "b", "c", "d"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ino := uint64(1)
		for _, n := range names {
			res, err := tr.Call(ctx, wire.Lookup, wire.Params{Namespace: "demo", Inode: ino, Name: n})
			if err != nil {
				b.Fatal(err)
			}
			ino = res.Attr.Ino
		}
	}
}
