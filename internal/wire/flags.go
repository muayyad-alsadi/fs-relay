package wire

// Open flags on the wire. They are the Linux values on every platform.
// A Mac converts its own flags to these at its edge.
const (
	OpenAccMode uint32 = 0x3
	OpenCreate  uint32 = 0x40
	OpenExcl    uint32 = 0x80
	OpenTrunc   uint32 = 0x200
	OpenAppend  uint32 = 0x400
	OpenDSync   uint32 = 0x1000
	OpenSync    uint32 = 0x101000
)

// Rename flags on the wire, with the Linux values. A server refuses any
// other bit.
const (
	RenameNoReplace uint32 = 1
	RenameExchange  uint32 = 2
)
