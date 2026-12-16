//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tun2socks "github.com/xjasonlyu/tun2socks/v2/engine"
	_ "github.com/xjasonlyu/tun2socks/v2/dns"
)

// startPlatform creates the Wintun adapter through tun2socks and configures
// IPv4/IPv6 addressing, DNS servers and the split default routes (0.0.0.0/1 +
// 128.0.0.0/1) so the physical default route is never overwritten. Removing
// the adapter on stop removes its routes and DNS configuration with it.
//
// Requires an elevated process and wintun.dll next to the executable.
func (m *tunManager) startPlatform(req tunRequest) error {
	fmt.Fprintf(os.Stderr, "tun: starting adapter %q mtu=%d socks=127.0.0.1:%d dns=%s,%s ipv6=%v\n",
		req.Name, req.MTU, req.SocksPort, req.DNS1, req.DNS2, req.IPv6)

	key := &tun2socks.Key{
		Device:     "tun://" + req.Name,
		Proxy:      fmt.Sprintf("socks5://127.0.0.1:%d", req.SocksPort),
		MTU:        req.MTU,
		LogLevel:   req.LogLevel,
		UDPTimeout: time.Duration(req.UDPTimeoutSec) * time.Second,
	}
	tun2socks.Insert(key)
	if err := tun2socks.Start(); err != nil {
		return fmt.Errorf("tun2socks start: %w", err)
	}

	rollback := func(err error) error {
		_ = tun2socks.Stop()
		return err
	}

	mask := prefixToMask(30)
	ipv4 := [][]string{
		{"interface", "ipv4", "set", "address", "name=" + req.Name, "static", req.Address, mask},
		{"interface", "ipv4", "set", "dnsservers", "name=" + req.Name, "static", req.DNS1, "primary"},
		{"interface", "ipv4", "add", "dnsservers", "name=" + req.Name, req.DNS2, "index=2"},
		{"interface", "ipv4", "add", "route", "prefix=0.0.0.0/1", "interface=" + req.Name, "metric=1", "store=active"},
		{"interface", "ipv4", "add", "route", "prefix=128.0.0.0/1", "interface=" + req.Name, "metric=1", "store=active"},
	}
	for _, args := range ipv4 {
		if err := runNetsh(args); err != nil {
			return rollback(err)
		}
	}

	if req.IPv6 {
		ipv6 := [][]string{
			{"interface", "ipv6", "set", "address", "interface=" + req.Name, req.Address6 + "/64"},
			{"interface", "ipv6", "add", "route", "prefix=::/1", "interface=" + req.Name, "metric=1", "store=active"},
			{"interface", "ipv6", "add", "route", "prefix=8000::/1", "interface=" + req.Name, "metric=1", "store=active"},
		}
		for _, args := range ipv6 {
			if err := runNetsh(args); err != nil {
				return rollback(err)
			}
		}
	}

	_ = exec.Command("ipconfig", "/flushdns").Run()
	fmt.Fprintf(os.Stderr, "tun: adapter %q up\n", req.Name)
	return nil
}

func (m *tunManager) stopPlatform() error {
	fmt.Fprintln(os.Stderr, "tun: stopping adapter")
	_ = tun2socks.Stop()
	_ = exec.Command("ipconfig", "/flushdns").Run()
	return nil
}

func runNetsh(args []string) error {
	cmd := exec.Command("netsh", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if text == "" {
			text = err.Error()
		}
		return fmt.Errorf("netsh %s: %s", strings.Join(args, " "), text)
	}
	return nil
}

// prefixToMask converts a small IPv4 prefix length to dotted-decimal mask.
func prefixToMask(bits int) string {
	if bits < 0 || bits > 32 {
		return "255.255.255.252"
	}
	var v uint32
	if bits == 0 {
		v = 0
	} else {
		v = ^uint32(0) << (32 - bits)
	}
	return strconv.Itoa(int(v>>24)) + "." + strconv.Itoa(int((v>>16)&0xff)) + "." +
		strconv.Itoa(int((v>>8)&0xff)) + "." + strconv.Itoa(int(v&0xff))
}
