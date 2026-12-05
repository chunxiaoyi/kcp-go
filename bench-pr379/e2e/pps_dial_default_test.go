//go:build !kcppr

package kcp_test

import (
	"errors"
	"os"

	kcp "github.com/xtaci/kcp-go/v5"
)

func ppsDial(raddr string) (*kcp.UDPSession, error) {
	if os.Getenv("KCP_PPS_CONNECTED") == "1" {
		return nil, errors.New("connected dial needs the PR #379 tree (-tags kcppr)")
	}
	return kcp.DialWithOptions(raddr, nil, 0, 0)
}
