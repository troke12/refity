package netutil

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	t.Cleanup(resetTrustedProxies)
	cases := []struct {
		name, remote, xff, want string
	}{
		{"direct client, no header", "203.0.113.5:4000", "", "203.0.113.5"},
		// The bug this replaces: a client talking to us directly picks its own address.
		{"untrusted peer cannot spoof", "203.0.113.5:4000", "1.2.3.4", "203.0.113.5"},
		{"trusted proxy, client appended by it", "172.18.0.3:5000", "198.51.100.9", "198.51.100.9"},
		// The client wrote "1.2.3.4" itself; our proxy appended the real address on the right.
		{"client-written entries are skipped", "172.18.0.3:5000", "1.2.3.4, 198.51.100.9", "198.51.100.9"},
		{"chain of trusted proxies", "127.0.0.1:1", "198.51.100.9, 10.0.0.2, 172.17.0.1", "198.51.100.9"},
		{"all hops trusted", "127.0.0.1:1", "10.0.0.2", "10.0.0.2"},
		{"garbage stops the walk", "127.0.0.1:1", "198.51.100.9, nonsense, 10.0.0.2", "10.0.0.2"},
		{"trusted proxy without header", "127.0.0.1:1", "", "127.0.0.1"},
		{"ipv6 peer", "[2001:db8::1]:443", "1.2.3.4", "2001:db8::1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := ClientIP(r); got != c.want {
			t.Errorf("%s: ClientIP = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSetTrustedProxies(t *testing.T) {
	t.Cleanup(resetTrustedProxies)
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "198.51.100.1:443" // a CDN edge in front of us
	r.Header.Set("X-Forwarded-For", "203.0.113.50")
	if got := ClientIP(r); got != "198.51.100.1" {
		t.Fatalf("untrusted edge: got %q", got)
	}
	if err := SetTrustedProxies("198.51.100.0/24"); err != nil {
		t.Fatal(err)
	}
	if got := ClientIP(r); got != "203.0.113.50" {
		t.Fatalf("trusted edge: got %q, want the client behind it", got)
	}
	// The defaults stay trusted: adding a CDN must not un-trust the bundled nginx.
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "172.18.0.3:5000"
	r2.Header.Set("X-Forwarded-For", "203.0.113.60")
	if got := ClientIP(r2); got != "203.0.113.60" {
		t.Fatalf("bundled proxy after adding CDN ranges: got %q", got)
	}
	for _, bad := range []string{"not-a-cidr", " ", ","} {
		if err := SetTrustedProxies(bad); err == nil {
			t.Errorf("SetTrustedProxies(%q) accepted", bad)
		}
	}
}

func TestClientIPReadsEveryHeaderLine(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:1"
	r.Header.Add("X-Forwarded-For", "6.6.6.6")      // written by the client
	r.Header.Add("X-Forwarded-For", "198.51.100.9") // added as a second line by our proxy
	if got := ClientIP(r); got != "198.51.100.9" {
		t.Fatalf("got %q, want the proxy-added address", got)
	}
}
