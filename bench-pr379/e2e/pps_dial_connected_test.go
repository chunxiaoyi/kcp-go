//go:build kcppr

package kcp_test

import (
	"math/rand/v2"
	"net"
	"os"

	kcp "github.com/xtaci/kcp-go/v5"
	"github.com/xtaci/xlib-go/net/socket/adapters/connected"
)

// KCP_PPS_CONNECTED=1: connected UDP socket wrapped by xlib-go's connected
// adapter, handed to kcp.NewConn4 with ownConn=true (PR #379 only).
func ppsDial(raddr string) (*kcp.UDPSession, error) {
	if os.Getenv("KCP_PPS_CONNECTED") != "1" {
		return kcp.DialWithOptions(raddr, nil, 0, 0)
	}
	ra, err := net.ResolveUDPAddr("udp", raddr)
	if err != nil {
		return nil, err
	}
	uc, err := net.DialUDP("udp", nil, ra)
	if err != nil {
		return nil, err
	}
	s, err := kcp.NewConn4(rand.Uint32(), ra, nil, 0, 0, true, connected.NewUDPConn(uc))
	if err != nil {
		uc.Close()
	}
	return s, err
}
