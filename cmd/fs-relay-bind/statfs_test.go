package main

import (
	"context"
	"testing"
	"time"

	"fs-relay/internal/wire"

	"github.com/hanwen/go-fuse/v2/fuse"
)

// statfsCaller answers STATFS with a fixed filesystem and counts the calls.
type statfsCaller struct{ fakeCaller }

func (s *statfsCaller) Call(ctx context.Context, method string, p wire.Params) (wire.Result, error) {
	res, err := s.fakeCaller.Call(ctx, method, p)
	if method == wire.Statfs {
		res.Stat = &wire.FSStat{Blocks: 10, Bsize: 4096}
	}
	return res, err
}

func TestStatfsTTL(t *testing.T) {
	cases := []struct {
		name string
		gap  time.Duration
		want int // calls when statfsTTL > 0
	}{
		{"inside the TTL", statfsTTL / 2, 1},
		{"past the TTL", statfsTTL + time.Nanosecond, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &statfsCaller{}
			now := time.Unix(100, 0)
			n := &node{c: f, ino: 5, sf: &statfsCache{now: func() time.Time { return now }}}
			var out fuse.StatfsOut
			if errno := n.Statfs(context.Background(), &out); errno != 0 {
				t.Fatal(errno)
			}
			now = now.Add(tc.gap)
			if errno := n.Statfs(context.Background(), &out); errno != 0 {
				t.Fatal(errno)
			}
			want := tc.want
			if statfsTTL == 0 {
				want = 2
			}
			if got := f.count(wire.Statfs); got != want {
				t.Fatalf("%d statfs calls, want %d", got, want)
			}
		})
	}
}
