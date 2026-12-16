package config

import "testing"

func TestProxyHeaderConfiguration(t *testing.T) {
	c := Defaults()
	if c.ProxyHeaderName != "X-Kaltura-Proxy" || c.ProxyHeaderValue != "dumpApiRequest" {
		t.Fatal("C fallback proxy header defaults changed")
	}
	for _, name := range []string{"", "bad header", "bad:header", "bad\r\nHeader"} {
		c.ProxyHeaderName = name
		if c.Validate() == nil {
			t.Fatalf("accepted invalid header name %q", name)
		}
	}
	c.ProxyHeaderName = "X-Fallback-Request"
	for _, value := range []string{"yes\r\nInjected: value", "bad\x00value", "bad\x7fvalue"} {
		c.ProxyHeaderValue = value
		if c.Validate() == nil {
			t.Fatalf("accepted invalid header value %q", value)
		}
	}
	c.ProxyHeaderValue = "yes\tok"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}
