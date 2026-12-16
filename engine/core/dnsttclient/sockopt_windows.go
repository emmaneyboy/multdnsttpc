//go:build windows

package dnsttclient

import (
	"strings"

	"golang.org/x/sys/windows"
)

// applySocketOptions is the Windows variant of the socket tuning hook. The
// Windows syscall package takes a Handle instead of an int file descriptor, so
// the calls go through golang.org/x/sys/windows.
func applySocketOptions(fd uintptr, network string, opts Options) {
	h := windows.Handle(fd)
	if strings.HasPrefix(network, "tcp") && opts.TCPNoDelay {
		_ = windows.SetsockoptInt(h, windows.IPPROTO_TCP, windows.TCP_NODELAY, 1)
	}
	if opts.SendBufferBytes > 0 {
		_ = windows.SetsockoptInt(h, windows.SOL_SOCKET, windows.SO_SNDBUF, opts.SendBufferBytes)
	}
	if opts.RecvBufferBytes > 0 {
		_ = windows.SetsockoptInt(h, windows.SOL_SOCKET, windows.SO_RCVBUF, opts.RecvBufferBytes)
	}
}
