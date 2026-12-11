package web

import (
	"net"
	"testing"
)

func TestOnlyPublicAddresses(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "192.168.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::ffff:127.0.0.1", "fd00::1"} {
		if public(net.ParseIP(ip)) {
			t.Errorf("%s counted as public", ip)
		}
	}
	if !public(net.ParseIP("93.184.216.34")) {
		t.Error("a public address was refused")
	}
}
