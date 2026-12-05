//go:build kcppr

package main

import (
	"math/rand/v2"
	"net"

	kcp "github.com/xtaci/kcp-go/v5"
	"github.com/xtaci/xlib-go/net/socket/adapters/connected"
)

// dialConnected opens a connected UDP socket (connect(2) to the server),
// wraps it with xlib-go's connected adapter so writes go out with write(2)
// and no destination address, and hands it to kcp with ownConn=true.
func dialConnected(addr string) (*kcp.UDPSession, error) {
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	uc, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return nil, err
	}
	s, err := kcp.NewConn4(rand.Uint32(), raddr, nil, 0, 0, true, connected.NewUDPConn(uc))
	if err != nil {
		uc.Close()
		return nil, err
	}
	return s, nil
}
