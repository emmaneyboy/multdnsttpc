//go:build !windows

package dnsttclient

import (
	"strings"
	"syscall"
)

// applySocketOptions tunes TCP_NODELAY and socket buffers at socket creation.
// The Android/Linux build keeps the original syscall path.
func applySocketOptions(fd uintptr, network string, opts Options) {
	if strings.HasPrefix(network, "tcp") && opts.TCPNoDelay {
		_ = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_NODELAY, 1)
	}
	if opts.SendBufferBytes > 0 {
		_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, opts.SendBufferBytes)
	}
	if opts.RecvBufferBytes > 0 {
		_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, opts.RecvBufferBytes)
	}
}
