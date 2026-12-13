package wire

import (
	"syscall"
	"testing"
)

func TestDarwinFlagsToWire(t *testing.T) {
	tests := []struct {
		name string
		conv func(uint32) uint32
		host uint32
		want uint32
	}{
		{"read only", OpenToWire, syscall.O_RDONLY, 0},
		{"read write", OpenToWire, syscall.O_RDWR, 2},
		{"create excl", OpenToWire, syscall.O_WRONLY | syscall.O_CREAT | syscall.O_EXCL, 1 | OpenCreate | OpenExcl},
		{"trunc is not append", OpenToWire, syscall.O_TRUNC, OpenTrunc},
		{"append", OpenToWire, syscall.O_APPEND, OpenAppend},
		{"sync is not excl", OpenToWire, syscall.O_SYNC, OpenSync},
		{"dsync", OpenToWire, syscall.O_DSYNC, OpenDSync},
		{"nonblock dropped", OpenToWire, syscall.O_NONBLOCK, 0},
		{"rename none", RenameToWire, 0, 0},
		{"rename excl", RenameToWire, renameExcl, RenameNoReplace},
		{"rename swap", RenameToWire, renameSwap, RenameExchange},
		{"rename other bit dropped", RenameToWire, 0x1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.conv(tt.host); got != tt.want {
				t.Fatalf("%#x = %#x, want %#x", tt.host, got, tt.want)
			}
		})
	}
}
