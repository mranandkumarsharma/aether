package web

import (
	"net"
	"testing"
)

func TestOnlyPublicAddresses(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "192.168.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::ffff:127.0.0.1", "fd00::1",
		// Ways of writing an IPv4 address inside an IPv6 one, and ranges no site has.
		"64:ff9b::7f00:1", "64:ff9b::a01:203", "64:ff9b:1::1", "2002:7f00:1::1", "2002:c0a8:1::", "::7f00:1", "2001:0:1:2::3",
		"0.1.2.3", "192.0.0.8", "240.0.0.1", "255.255.255.255"} {
		if public(net.ParseIP(ip)) {
			t.Errorf("%s counted as public", ip)
		}
	}
	// On a network of IPv6 only, a public IPv4 site is reached as 64:ff9b::/96.
	for _, ip := range []string{"93.184.216.34", "2606:2800:220:1::1", "64:ff9b::5db8:d822", "2002:5db8:d822::1"} {
		if !public(net.ParseIP(ip)) {
			t.Errorf("%s, a public address, was refused", ip)
		}
	}
}
