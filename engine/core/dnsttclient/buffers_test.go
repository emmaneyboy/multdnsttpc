package dnsttclient

import "testing"

func TestSmuxBuffersNeverInvert(t *testing.T) {
	send, recv := smuxBuffers(32*1024, 16*1024)
	if send > recv {
		t.Fatalf("send %d > recv %d", send, recv)
	}
}

func TestKCPWindowBounds(t *testing.T) {
	if got := kcpWindow(0); got < 64 {
		t.Fatalf("kcpWindow(0) = %d, want >= 64", got)
	}
	if got := kcpWindow(16 * 1024 * 1024); got > 512 {
		t.Fatalf("kcpWindow(large) = %d, want <= 512", got)
	}
}
