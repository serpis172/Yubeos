//go:build !unix

package privd

import (
	"errors"
	"net"
	"os"
)

func sendFD(conn net.Conn, f *os.File) error {
	return errors.New("privd: file descriptors unsupported")
}
