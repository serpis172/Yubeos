//go:build unix

package priv

import (
	"context"
	"fmt"
	"net"
	"os"
	"syscall"
)

// CallFD is Call for methods that hand back a file descriptor in addition to the JSON result (pty.spawn).
// The descriptor arrives with SCM_RIGHTS immediately after the response frame.
func (c *Client) CallFD(ctx context.Context, method string, meta Meta, params, result any) (*os.File, error) {
	return c.call(ctx, method, meta, params, result, true)
}

func recvFD(conn net.Conn) (*os.File, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, fmt.Errorf("priv: not a Unix connection")
	}
	buf := make([]byte, 1)
	oob := make([]byte, syscall.CmsgSpace(4))
	_, oobn, _, _, err := uc.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, err
	}
	msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return nil, err
	}
	for i := range msgs {
		fds, err := syscall.ParseUnixRights(&msgs[i])
		if err != nil {
			continue
		}
		if len(fds) > 0 {
			return os.NewFile(uintptr(fds[0]), "priv-fd"), nil
		}
	}
	return nil, fmt.Errorf("priv: helper did not send a file descriptor")
}
