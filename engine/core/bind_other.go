//go:build !windows

package core

// bindOutboundToInterface is Windows-only: on Android/Linux the VPN protects
// sockets through the SocketProtector instead.
func bindOutboundToInterface(fd uintptr, ifIndex int) {}
