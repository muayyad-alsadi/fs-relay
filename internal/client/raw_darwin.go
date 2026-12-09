package client

import (
	"context"
	"errors"
	"net"
)

// spliceToPipe is not reached on Darwin: the mount never asks for a pipe read.
func spliceToPipe(ctx context.Context, c *net.TCPConn, pipeW, n int) (int, error) {
	return 0, errors.New("splice: not supported on this platform")
}
