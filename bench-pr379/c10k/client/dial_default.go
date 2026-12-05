//go:build !kcppr

package main

import (
	"errors"

	kcp "github.com/xtaci/kcp-go/v5"
)

// dialConnected needs NewConn4 and xlib-go's connected adapter, which only
// exist on PR #379; build with -tags kcppr there.
func dialConnected(addr string) (*kcp.UDPSession, error) {
	return nil, errors.New("connected dial needs the PR #379 tree (-tags kcppr)")
}
