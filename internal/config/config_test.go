package config

import "testing"

func TestReachingThePageFromOtherComputersNeedsHTTPSAndAName(t *testing.T) {
	ok := []Config{
		{Addr: "127.0.0.1:7878"},
		{Addr: "127.0.0.1:7878", PublicURL: "https://my-mac.example.ts.net"},
		{Addr: "[::1]:7878", PublicURL: "https://my-mac.example.ts.net:8443"},
		{Addr: "0.0.0.0:7878", PublicURL: "https://aether.example.com", TLSCert: "c.pem", TLSKey: "k.pem"},
		{Addr: "127.0.0.1:7878", TLSCert: "c.pem", TLSKey: "k.pem"},
	}
	for _, c := range ok {
		if err := c.Check(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	bad := map[string]Config{
		"plain http address":          {Addr: "127.0.0.1:7878", PublicURL: "http://my-mac.example.ts.net"},
		"a path":                      {Addr: "127.0.0.1:7878", PublicURL: "https://example.com/aether"},
		"a user":                      {Addr: "127.0.0.1:7878", PublicURL: "https://me@example.com"},
		"the network, no https":       {Addr: "0.0.0.0:7878", PublicURL: "https://aether.example.com"},
		"the network, no name":        {Addr: "0.0.0.0:7878", TLSCert: "c.pem", TLSKey: "k.pem"},
		"a LAN address, nothing":      {Addr: "192.168.1.5:7878"},
		"half a certificate":          {Addr: "127.0.0.1:7878", TLSCert: "c.pem"},
		"not an address":              {Addr: "localhost"},
		"a name that is not loopback": {Addr: "localhost:7878"},
	}
	for why, c := range bad {
		if err := c.Check(); err == nil {
			t.Errorf("%s: accepted", why)
		}
	}
	if h := (Config{PublicURL: "https://my-mac.example.ts.net:8443"}).PublicHost(); h != "my-mac.example.ts.net:8443" {
		t.Errorf("public host = %q", h)
	}
}
