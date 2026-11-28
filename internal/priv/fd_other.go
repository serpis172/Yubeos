//go:build !unix

package priv

import (
	"context"
	"os"
)

// CallFD is unavailable where Unix sockets cannot pass descriptors (the terminal needs Linux).
func (c *Client) CallFD(ctx context.Context, method string, meta Meta, params, result any) (*os.File, error) {
	return nil, Errorf(CodeUnavailable, "this platform cannot pass file descriptors")
}

func recvFD(conn interface{}) (*os.File, error) { return nil, ErrUnavailable }
