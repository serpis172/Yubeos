//go:build unix

package privd

import (
	"fmt"
	"net"
	"os"
	"syscall"
)

// sendFD passes f to the peer with SCM_RIGHTS. The caller keeps ownership of its own descriptor.
func sendFD(conn net.Conn, f *os.File) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return fmt.Errorf("privd: not a Unix connection")
	}
	rights := syscall.UnixRights(int(f.Fd()))
	_, _, err := uc.WriteMsgUnix([]byte{1}, rights, nil)
	return err
}
