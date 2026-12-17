//go:build windows

package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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

	if err := ensureWintunDLL(); err != nil {
		return err
	}

	proxyHost := fmt.Sprintf("127.0.0.1:%d", req.SocksPort)
	if strings.TrimSpace(req.RemoteHost) != "" {
		proxyHost = net.JoinHostPort(strings.TrimSpace(req.RemoteHost), strconv.Itoa(req.RemotePort))
		fmt.Fprintf(os.Stderr, "tun: link mode, upstream SOCKS5 %s\n", proxyHost)
	}
	proxyURL := &url.URL{
		Scheme: "socks5",
		Host:   proxyHost,
	}
	if req.SocksUser != "" {
		// tun2socks supports SOCKS5 username/password auth through the proxy
		// URL, which keeps TUN mode working when Hotshare auth is enabled.
		proxyURL.User = url.UserPassword(req.SocksUser, req.SocksPass)
	}
	proxyText := proxyURL.String()
	key := &tun2socks.Key{
		Device:     "tun://" + req.Name,
		Proxy:      proxyText,
		MTU:        req.MTU,
		LogLevel:   req.LogLevel,
		UDPTimeout: time.Duration(req.UDPTimeoutSec) * time.Second,
	}
	// A remote proxy that is not on a directly connected subnet must keep using
	// the physical route, otherwise its own packets would re-enter the TUN.
	if req.BypassIP != "" && req.BypassGateway != "" && req.BypassIfIndex > 0 {
		args := []string{"interface", "ipv4", "add", "route", "prefix=" + req.BypassIP + "/32",
			"interface=" + strconv.Itoa(req.BypassIfIndex), "nexthop=" + req.BypassGateway, "metric=1", "store=active"}
		if err := runNetsh(args); err != nil {
			return fmt.Errorf("could not pin the route to the remote proxy: %w", err)
		}
		m.bypassArgs = []string{"interface", "ipv4", "delete", "route", "prefix=" + req.BypassIP + "/32",
			"interface=" + strconv.Itoa(req.BypassIfIndex), "nexthop=" + req.BypassGateway}
	}
	tun2socks.Insert(key)
	if err := tun2socks.Start(); err != nil {
		m.removeBypass()
		return fmt.Errorf("tun2socks start (Wintun adapter %q): %w", req.Name, tunHint(err))
	}

	rollback := func(err error) error {
		_ = tun2socks.Stop()
		m.removeBypass()
		_ = exec.Command("ipconfig", "/flushdns").Run()
		return err
	}

	mask := prefixToMask(30)
	if err := runNetshRetry([]string{"interface", "ipv4", "set", "address", "name=" + req.Name, "static", req.Address, mask}, 4); err != nil {
		return rollback(err)
	}
	ipv4 := [][]string{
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
	fmt.Fprintf(os.Stderr, "tun: adapter %q up (routes 0.0.0.0/1 + 128.0.0.0/1, dns %s,%s)\n", req.Name, req.DNS1, req.DNS2)
	return nil
}

func (m *tunManager) stopPlatform() error {
	fmt.Fprintln(os.Stderr, "tun: stopping adapter")
	if err := tun2socks.Stop(); err != nil {
		fmt.Fprintf(os.Stderr, "tun: stop warning: %v\n", err)
	}
	m.removeBypass()
	_ = exec.Command("ipconfig", "/flushdns").Run()
	return nil
}

// removeBypass deletes the /32 route added for a remote proxy, if any.
func (m *tunManager) removeBypass() {
	if len(m.bypassArgs) == 0 {
		return
	}
	if err := runNetsh(m.bypassArgs); err != nil {
		fmt.Fprintf(os.Stderr, "tun: bypass route cleanup warning: %v\n", err)
	}
	m.bypassArgs = nil
}

func ensureWintunDLL() error {
	if exe, err := os.Executable(); err == nil {
		if st, serr := os.Stat(filepath.Join(filepath.Dir(exe), "wintun.dll")); serr == nil && !st.IsDir() {
			return nil
		}
	}
	if st, err := os.Stat("wintun.dll"); err == nil && !st.IsDir() {
		return nil
	}
	if _, err := exec.LookPath("wintun.dll"); err == nil {
		return nil
	}
	return errors.New("wintun.dll was not found next to the engine sidecar; reinstall or rebuild multdnstt so the embedded wintun.dll is extracted")
}

func tunHint(err error) error {
	if err == nil {
		return nil
	}
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "access is denied") || strings.Contains(text, "permission") || strings.Contains(text, "privilege") {
		return fmt.Errorf("%w (run multdnstt as administrator so Wintun can create the adapter)", err)
	}
	return err
}

func runNetshRetry(args []string, attempts int) error {
	if attempts < 1 {
		attempts = 1
	}
	var err error
	for i := 0; i < attempts; i++ {
		if err = runNetsh(args); err == nil {
			return nil
		}
		if i+1 < attempts {
			time.Sleep(300 * time.Millisecond)
		}
	}
	return err
}

func runNetsh(args []string) error {
	cmd := exec.Command("netsh", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if text == "" {
			text = err.Error()
		}
		wrapped := fmt.Errorf("netsh %s: %s", strings.Join(args, " "), text)
		lower := strings.ToLower(text)
		if strings.Contains(lower, "access is denied") || strings.Contains(lower, "requires elevation") {
			return fmt.Errorf("%w (run multdnstt as administrator)", wrapped)
		}
		return wrapped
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
