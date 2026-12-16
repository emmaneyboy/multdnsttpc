//go:build windows

package core

import (
	"encoding/binary"

	"golang.org/x/sys/windows"
)

// Both IP_UNICAST_IF (IPv4) and IPV6_UNICAST_IF (IPv6) use option number 31.
// The IPv4 option expects the interface index in network byte order while the
// IPv6 option expects host byte order.
const (
	optUnicastIf = 31
)

// bindOutboundToInterface forces the socket to send through the given
// interface regardless of the routing table (used while a TUN adapter owns the
// default route on Windows).
func bindOutboundToInterface(fd uintptr, ifIndex int) {
	h := windows.Handle(fd)
	idx := uint32(ifIndex)
	var v4 [4]byte
	binary.BigEndian.PutUint32(v4[:], idx)
	_ = windows.SetsockoptInt(h, windows.IPPROTO_IP, optUnicastIf, int(binary.LittleEndian.Uint32(v4[:])))
	_ = windows.SetsockoptInt(h, windows.IPPROTO_IPV6, optUnicastIf, ifIndex)
}
