package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestDirectPolicy(t *testing.T) {
	const base = "http://127.0.0.1:8896/api/files"
	for _, raw := range []string{
		base + "/eb1271dd2923bb403b88efe9a7a0ff7c/stream",
		base + "/file%20name.mp4?token=%2Ftest",
		"https://example.com/movie.mp4?sig=z%2Fh%3D",
		"http://example.org:80/movie.mp4",
		"https://8.8.8.8:443/clip%20one.mp4",
		"https://[2606:4700:4700::1111]/stream",
	} {
		if err := ValidateDirectURL(raw, base+"/"); err != nil {
			t.Errorf("rejected %s: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"", "video.mp4", "//example.org/video", "file:///test", "ftp://example.org/movie.mp4",
		"http://user@example.org/video", "http://example.org/a#part", "http://example.org/a#",
		"http://example.org:443/a", "https://example.org:80/a", "http://example.org:/a",
		"http://localhost/clip", "http://localhost./clip", "http://127.1/clip",
		"http://169.254.169.254/clip", "http://[::1]/clip", "http://[fe80::1%25eth0]/clip",
		"http://127.0.0.1:8896/admin", "https://127.0.0.1:8896/api/files/x",
		"http://127.0.0.1/api/files/x", "http://127.0.0.1:8888/api/files/x",
		base + "-backup/a", base + "/../x", base + "/%2e%2e/x", base + "/%252e%252e/x",
		base + "/%2e%2e%2fx", base + "/a%5C..%5Cx", base + "//a", base + "/..;/admin",
		base + "/../", base + "/%00", base + "/x#fragment", base + "/a%2Fb",
	} {
		if err := ValidateDirectURL(raw, base); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if err := ValidateDirectURL(base+"/x", ""); err == nil {
		t.Error("accepted private URL without configured origin")
	}
}

func TestDirectDial(t *testing.T) {
	for _, host := range []string{
		"0.1.2.3", "127.0.0.2", "169.254.169.254", "168.63.129.16", "100.100.100.200", "10.0.0.1",
		"172.31.255.255", "192.168.1.1", "192.0.2.1", "198.18.0.1", "203.0.113.1", "225.0.0.1", "250.0.0.1",
		"::", "::1", "::ffff:10.0.0.1", "2001:db8::1", "2002:7f00:1::", "64:ff9b::7f00:1",
		"fe80::1", "fc00::1", "ff02::1", "example.org",
	} {
		if err := checkDirectIP("tcp", net.JoinHostPort(host, "443"), nil); !errors.Is(err, errDirectURL) {
			t.Errorf("allowed non-public dial %q", host)
		}
	}
	for _, host := range []string{"8.8.4.4", "2606:4700:4700::1111"} {
		if err := checkDirectIP("tcp", net.JoinHostPort(host, "443"), nil); err != nil {
			t.Errorf("rejected public dial %q: %v", host, err)
		}
	}
}

func TestDirectClientRangeIsolation(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Api-Key") != "" {
			t.Error("credentials escaped to direct media origin")
		}
		switch r.URL.Path {
		case "/api/files/clip/stream":
			a, b, err := ParseRange(r.Header.Get("Range"), 4)
			if err != nil {
				t.Error(err)
				http.Error(w, "bad range", 416)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/4", a, b))
			w.WriteHeader(206)
			io.WriteString(w, "data"[a:b+1])
		case "/api/files/redirect":
			http.Redirect(w, r, "/admin", http.StatusFound)
		default:
			t.Errorf("unexpected outbound request %q", r.URL.Path)
		}
	}))
	defer s.Close()
	template := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{
		MaxResponseHeaderBytes: 8192, Proxy: func(*http.Request) (*url.URL, error) {
			t.Error("template proxy inherited")
			return nil, errors.New("unexpected proxy")
		},
	}}
	c := NewDirectClient(template, s.URL+"/api/files")
	defer c.CloseIdleConnections()
	rt := c.Transport.(*directTransport)
	if c.Timeout != template.Timeout || rt.public == rt.trusted || rt.trusted.MaxResponseHeaderBytes != 8192 ||
		rt.public.Proxy != nil || rt.trusted.Proxy != nil {
		t.Fatal("invalid direct transport configuration")
	}
	rd, err := OpenHTTP(context.Background(), c, s.URL+"/api/files/clip/stream", map[string]string{
		"Authorization": "test", "X-Api-Key": "test", "Cookie": "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	buf := make([]byte, 4)
	if n, err := rd.ReadAt(buf, 0); n != len(buf) || err != nil || string(buf) != "data" {
		t.Fatalf("invalid range data %q: %v", buf, err)
	}
	if resp, err := c.Get(s.URL + "/admin"); !errors.Is(err, errDirectURL) {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatalf("wrong path on pooled connection: %v", err)
	}
	resp, err := c.Get(s.URL + "/api/files/redirect")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound || calls.Load() != 3 {
		t.Fatalf("unexpected redirect handling: status %d, requests %d", resp.StatusCode, calls.Load())
	}
}
