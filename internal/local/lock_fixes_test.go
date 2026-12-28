package local

import (
	"fmt"
	"syscall"
	"testing"

	"fs-relay/internal/wire"
)

func flockParams(ino, fh uint64, client string, owner uint64, typ uint32) wire.Params {
	p := lp(ino, fh, client, owner, typ, 0, 0)
	p.Flags = wire.FlagFlock
	return p
}

func TestFlockRefusedNoOwnerLeak(t *testing.T) {
	cases := []struct {
		name     string
		holdType uint32
		tryType  uint32
		wantErr  syscall.Errno
	}{
		{"write blocks read", wire.LockWrite, wire.LockRead, syscall.EAGAIN},
		{"write blocks write", wire.LockWrite, wire.LockWrite, syscall.EAGAIN},
		{"read blocks write", wire.LockRead, wire.LockWrite, syscall.EAGAIN},
		{"invalid type rejected", wire.LockWrite, 99, syscall.EINVAL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr, _ := newTree(t)
			ino, fh := lockFile(t, tr, "a")
			call(t, tr, wire.Setlk, flockParams(ino, fh, "holder", 1, tc.holdType))

			for i := range 32 {
				client := fmt.Sprintf("c%d", i)
				_, err := tr.Call(t.Context(), wire.Setlk, flockParams(ino, 0, client, uint64(i+2), tc.tryType))
				wantErrno(t, err, tc.wantErr)
			}
			call(t, tr, wire.Setlk, flockParams(ino, 0, "ghost", 999, wire.LockUnlock))

			tr.mu.Lock()
			e, ok := tr.entry("demo", ino)
			owners := 0
			if ok && e.locks != nil {
				owners = len(e.locks.owners)
			}
			tr.mu.Unlock()
			if owners != 1 {
				t.Fatalf("owners = %d, want 1", owners)
			}
		})
	}
}

type lockStep struct {
	client string
	owner  uint64
	typ    uint32
	start  uint64
	size   uint64
	want   syscall.Errno
}

func runLockSteps(t *testing.T, tr *Tree, ino, fh uint64, steps []lockStep) {
	t.Helper()
	for i, s := range steps {
		_, err := tr.Call(t.Context(), wire.Setlk, lp(ino, fh, s.client, s.owner, s.typ, s.start, s.size))
		if s.want == 0 && err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if s.want != 0 {
			wantErrno(t, err, s.want)
		}
	}
}

func TestPOSIXRangeSplitAndConflict(t *testing.T) {
	cases := []struct {
		name  string
		steps []lockStep
	}{
		{
			name: "downgrade middle splits write into two writes and one read",
			steps: []lockStep{
				{"A", 1, wire.LockWrite, 0, 100, 0},
				{"A", 1, wire.LockRead, 20, 30, 0},
				{"B", 2, wire.LockRead, 20, 30, 0},
				{"B", 2, wire.LockWrite, 20, 30, syscall.EAGAIN},
				{"B", 2, wire.LockRead, 19, 2, syscall.EAGAIN},
				{"B", 2, wire.LockRead, 49, 2, syscall.EAGAIN},
				{"B", 2, wire.LockUnlock, 20, 30, 0},
			},
		},
		{
			name: "edge trims preserve inner range",
			steps: []lockStep{
				{"A", 1, wire.LockWrite, 0, 100, 0},
				{"A", 1, wire.LockUnlock, 0, 20, 0},
				{"A", 1, wire.LockUnlock, 80, 20, 0},
				{"B", 2, wire.LockWrite, 0, 20, 0},
				{"B", 2, wire.LockWrite, 80, 20, 0},
				{"B", 2, wire.LockWrite, 20, 1, syscall.EAGAIN},
				{"B", 2, wire.LockWrite, 79, 1, syscall.EAGAIN},
			},
		},
		{
			name: "unlock disjoint range keeps lock",
			steps: []lockStep{
				{"A", 1, wire.LockWrite, 10, 20, 0},
				{"A", 1, wire.LockUnlock, 50, 10, 0},
				{"B", 2, wire.LockRead, 15, 5, syscall.EAGAIN},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr, _ := newTree(t)
			ino, fh := lockFile(t, tr, "a")
			runLockSteps(t, tr, ino, fh, tc.steps)
		})
	}
}

func TestSQLiteCanonicalConflicts(t *testing.T) {
	cases := []struct {
		name         string
		steps        []lockStep
		wantOverflow uint32
	}{
		{
			name: "pending read blocks other write until released",
			steps: []lockStep{
				{"A", 1, wire.LockRead, pendingByte, 1, 0},
				{"B", 2, wire.LockRead, pendingByte, 1, 0},
				{"C", 3, wire.LockWrite, pendingByte, 1, syscall.EAGAIN},
				{"A", 1, wire.LockUnlock, pendingByte, 1, 0},
				{"B", 2, wire.LockUnlock, pendingByte, 1, 0},
				{"C", 3, wire.LockWrite, pendingByte, 1, 0},
				{"A", 1, wire.LockRead, pendingByte, 1, syscall.EAGAIN},
			},
		},
		{
			name: "pending downgrade allows other reader",
			steps: []lockStep{
				{"A", 1, wire.LockWrite, pendingByte, 1, 0},
				{"B", 2, wire.LockRead, pendingByte, 1, syscall.EAGAIN},
				{"A", 1, wire.LockRead, pendingByte, 1, 0},
				{"B", 2, wire.LockRead, pendingByte, 1, 0},
				{"B", 2, wire.LockWrite, pendingByte, 1, syscall.EAGAIN},
			},
		},
		{
			name: "reserved write blocks other reserved write",
			steps: []lockStep{
				{"A", 1, wire.LockWrite, reservedByte, 1, 0},
				{"A", 1, wire.LockWrite, reservedByte, 1, 0},
				{"B", 2, wire.LockWrite, reservedByte, 1, syscall.EAGAIN},
				{"A", 1, wire.LockUnlock, reservedByte, 1, 0},
				{"B", 2, wire.LockWrite, reservedByte, 1, 0},
			},
		},
		{
			name: "shared exclusive blocks read and clears on downgrade",
			steps: []lockStep{
				{"A", 1, wire.LockWrite, sharedStart, 510, 0},
				{"B", 2, wire.LockRead, sharedStart, 510, syscall.EAGAIN},
				{"A", 1, wire.LockRead, sharedStart, 510, 0},
				{"B", 2, wire.LockRead, sharedStart, 510, 0},
				{"A", 1, wire.LockWrite, sharedStart, 510, syscall.EAGAIN},
			},
		},
		{
			name: "overflow span falls back and resets when unlocked",
			steps: []lockStep{
				{"A", 1, wire.LockWrite, sharedStart, 10, 0},
				{"B", 2, wire.LockRead, sharedStart, 510, syscall.EAGAIN},
				{"A", 1, wire.LockUnlock, sharedStart, 10, 0},
				{"B", 2, wire.LockRead, sharedStart, 510, 0},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr, _ := newTree(t)
			ino, fh := lockFile(t, tr, "a")
			runLockSteps(t, tr, ino, fh, tc.steps)
			tr.mu.Lock()
			e, ok := tr.entry("demo", ino)
			var overflow uint32
			if ok && e.locks != nil {
				overflow = e.locks.overflow
			}
			tr.mu.Unlock()
			if !ok || e.locks == nil {
				t.Fatalf("missing lock record for inode %d", ino)
			}
			if overflow != tc.wantOverflow {
				t.Fatalf("overflow = %d, want %d", overflow, tc.wantOverflow)
			}
		})
	}
}
