package main

import (
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// Only two disposable integration containers participate in this check.
func checkIsolation() {
	ip := net.ParseIP(os.Args[2])
	peer := os.Args[3]
	if ip == nil || !ip.IsPrivate() || !strings.HasPrefix(peer, "sd-") {
		os.Exit(2)
	}
	if _, e := os.Stat("/root/.cli-proxy-api/slotdock-marker"); !os.IsNotExist(e) {
		os.Exit(3)
	}
	if ips, e := net.LookupHost(peer); e == nil && len(ips) > 0 {
		os.Exit(4)
	}
	for _, kind := range []string{"tcp4", "udp4"} {
		c, e := net.DialTimeout(kind, ip.String()+":8317", time.Second)
		if e == nil {
			c.Close()
			os.Exit(5)
		}
	}
	addresses, e := net.InterfaceAddrs()
	if e != nil {
		os.Exit(6)
	}
	for _, a := range addresses {
		if addr, _, e := net.ParseCIDR(a.String()); e == nil && addr.To4() == nil && addr.IsGlobalUnicast() {
			os.Exit(7)
		}
	}
	table, e := os.ReadFile("/proc/net/route")
	if e != nil {
		os.Exit(8)
	}
	for _, line := range strings.Split(string(table), "\n") {
		col := strings.Fields(line)
		if len(col) > 1 && col[1] == "00000000" {
			os.Exit(9)
		}
	}
	fmt.Print("isolated")
}
