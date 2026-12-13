package wire

// OpenToWire returns the wire form of this system's open flags. The wire
// uses the Linux values, so on Linux the flags pass unchanged.
func OpenToWire(host uint32) uint32 {
	return host
}

// RenameToWire returns the wire form of this system's rename flags. On
// Linux they pass unchanged.
func RenameToWire(host uint32) uint32 {
	return host
}
