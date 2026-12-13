package wire

import "syscall"

// renameExcl and renameSwap are the macOS renamex_np flags.
const (
	renameSwap uint32 = 0x2
	renameExcl uint32 = 0x4
)

// openBits pairs each macOS open flag with its wire value. The access
// mode (read, write, or both) has the same values on both systems.
var openBits = [...]struct{ host, wire uint32 }{
	{syscall.O_CREAT, OpenCreate},
	{syscall.O_EXCL, OpenExcl},
	{syscall.O_TRUNC, OpenTrunc},
	{syscall.O_APPEND, OpenAppend},
	{syscall.O_DSYNC, OpenDSync},
	{syscall.O_SYNC, OpenSync},
}

// OpenToWire returns the wire form of macOS open flags. A flag the wire
// does not carry is dropped.
func OpenToWire(host uint32) uint32 {
	out := host & OpenAccMode
	for _, b := range openBits {
		if host&b.host != 0 {
			out |= b.wire
		}
	}
	return out
}

// RenameToWire returns the wire form of macOS rename flags: exclusive
// becomes no-replace, swap becomes exchange. Other bits are dropped.
func RenameToWire(host uint32) uint32 {
	var out uint32
	if host&renameExcl != 0 {
		out |= RenameNoReplace
	}
	if host&renameSwap != 0 {
		out |= RenameExchange
	}
	return out
}
