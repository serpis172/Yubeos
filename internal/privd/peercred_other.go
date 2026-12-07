//go:build !linux

package privd

import (
	"errors"
	"net"
)

// peerUID needs SO_PEERCRED, which only Linux provides. The helper ships for Linux; off it a connection carries no
// verifiable peer uid, so the caller fails closed instead of trusting the daemon.
func peerUID(net.Conn) (uint32, error) {
	return 0, errors.New("peer credentials need Linux")
}
