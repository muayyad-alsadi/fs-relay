package wire

import (
	"bytes"
	"testing"
)

func BenchmarkParamsRoundTrip(b *testing.B) {
	cases := []struct {
		name   string
		method string
		p      Params
	}{
		{"lookup", Lookup, Params{Namespace: "demo", Inode: 42, Name: "file.txt"}},
		{"read", Read, Params{Namespace: "demo", Inode: 42, Fh: 7, Offset: 1 << 20, Size: 128 << 10}},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				buf, err := MarshalRequest(tc.method, tc.p)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := DecodeRequest(bytes.NewReader(buf)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
