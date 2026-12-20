//go:build !windows

package core

import (
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
)

func verifyDesktopPeer(endpoint.Endpoint, net.Conn) bool { return false }
