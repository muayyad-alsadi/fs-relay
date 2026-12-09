package main

import "testing"

func TestRoute(t *testing.T) {
	const (
		min  = 128 << 10
		max  = 1 << 20
		ceil = 1 << 20
	)
	cases := []struct {
		write      bool
		n, lo, hi  int
		ceil, want path
	}{
		{false, 100, min, max, ceil, viaEnvelope},
		{false, min, 0, max, ceil, viaEnvelope},
		{false, min, min, max, ceil, viaRawPipe},
		{false, min, min, max, 0, viaRawBuf},
		{false, 2 << 20, min, max, ceil, viaEnvelope},
		{true, min, min, max, ceil, viaRawWrite},
		{true, 10, min, max, ceil, viaEnvelope},
	}
	for _, tc := range cases {
		if got := route(tc.write, tc.n, tc.lo, tc.hi, int(tc.ceil)); got != tc.want {
			t.Fatalf("write %v n %d: got %d want %d", tc.write, tc.n, got, tc.want)
		}
	}
}

// With no splice ceiling (Darwin), a read never takes the pipe path.
func TestRouteNoSplice(t *testing.T) {
	const min, max = 128 << 10, 1 << 20
	cases := []struct {
		name  string
		write bool
		n     int
		want  path
	}{
		{"small read", false, 100, viaEnvelope},
		{"window min read", false, min, viaRawBuf},
		{"window max read", false, max, viaRawBuf},
		{"above window read", false, max + 1, viaEnvelope},
		{"window write", true, min, viaRawWrite},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := route(tc.write, tc.n, min, max, 0)
			if got == viaRawPipe || got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
		})
	}
}
