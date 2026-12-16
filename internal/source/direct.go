package source

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"syscall"
	"time"
)

var errDirectURL = errors.New("direct media URL is not allowed")

// IsGlobalUnicast includes private, shared, documentation and reserved space.
// Limit IPv6 to global allocations, excluding transition/special-use ranges.
var directIPv6 = netip.MustParsePrefix("2000::/3")
var directExcluded = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), // Azure platform endpoint
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3ffe::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicIP(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !directIPv6.Contains(ip)) {
		return false
	}
	for _, excluded := range directExcluded {
		if excluded.Contains(ip) {
			return false
		}
	}
	return true
}

// net.Dialer invokes Control after DNS resolution, before each TCP connect.
// Check the actual socket destination, including retries and IPv6 fallback.
func checkDirectIP(_, address string, _ syscall.RawConn) error {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || !publicIP(endpoint.Addr()) {
		return errDirectURL
	}
	return nil
}

func validDirectURL(u *url.URL) bool {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" ||
		u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") ||
		strings.Contains(u.Host, "%") || u.Fragment != "" || u.RawFragment != "" {
		return false
	}
	// Reject encoded separators, double escaping and paths that could be
	// normalized differently by a storage API or an intervening reverse proxy.
	if strings.ContainsAny(u.Path, "\\%\x00\r\n") || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return false
	}
	p := strings.TrimSuffix(u.Path, "/")
	return u.Path == "" || u.Path == "/" || (strings.HasPrefix(p, "/") && path.Clean(p) == p && p != "/")
}

func directBase(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || !validDirectURL(u) || strings.Contains(raw, "#") {
		return nil
	}
	return u
}

// directRoute returns true only for the exact configured origin and path
// subtree. Requests to all other origins use a separate public-only pool.
func directRoute(u, base *url.URL) (bool, error) {
	if !validDirectURL(u) {
		return false, errDirectURL
	}
	if base != nil && u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host) {
		prefix := strings.TrimSuffix(base.Path, "/")
		if (u.Path == prefix || strings.HasPrefix(u.Path, prefix+"/")) && !strings.ContainsAny(u.Path, ";?#") {
			return true, nil
		}
		return false, errDirectURL
	}
	if port := u.Port(); port != "" && !((u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443")) {
		return false, errDirectURL
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicIP(ip) {
			return false, errDirectURL
		}
	} else if !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.Trim(host, ".0123456789") == "" {
		return false, errDirectURL
	}
	return false, nil
}

// ValidateDirectURL checks the URL and literal addresses without looking up
// DNS. Always use NewDirectClient for the subsequent probe and range reads.
func ValidateDirectURL(raw, trustedBase string) error {
	u, err := url.Parse(raw)
	if err != nil || strings.Contains(raw, "#") {
		return errDirectURL
	}
	_, err = directRoute(u, directBase(trustedBase))
	return err
}

func ValidateLocalMappingURL(raw string) error {
	if directBase(raw) == nil {
		return errDirectURL
	}
	return nil
}

type directTransport struct {
	base            *url.URL
	localMapping    bool
	public, trusted *http.Transport
}

func (t *directTransport) CloseIdleConnections() {
	t.public.CloseIdleConnections()
	t.trusted.CloseIdleConnections()
}

func (t *directTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return nil, errDirectURL
	}
	trusted := t.localMapping
	if trusted {
		if !validDirectURL(r.URL) {
			return nil, errDirectURL
		}
	} else {
		var err error
		trusted, err = directRoute(r.URL, t.base)
		if err != nil {
			return nil, err
		}
	}
	// Do not relay upstream credentials or caller-controlled routing headers.
	req := r.Clone(r.Context())
	req.Host = req.URL.Host
	req.Header = make(http.Header)
	for _, name := range []string{"Range", "If-Match", "If-Unmodified-Since", "Accept-Encoding"} {
		if v := r.Header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	if trusted {
		return t.trusted.RoundTrip(req)
	}
	return t.public.RoundTrip(req)
}

// NewDirectClient inherits only resource budgets. Proxies, cookies, custom
// dialers, TLS client credentials and redirects must not cross trust boundaries.
func NewDirectClient(template *http.Client, trustedBase string) *http.Client {
	return newMediaClient(template, trustedBase, false)
}

// NewLocalMappingClient is only for explicit HTTP(S) clips in trusted local
// mapping files. It must never be used for URLs supplied by a player or API.
func NewLocalMappingClient(template *http.Client) *http.Client {
	return newMediaClient(template, "", true)
}

func newMediaClient(template *http.Client, trustedBase string, localMapping bool) *http.Client {
	timeout := 30 * time.Second
	t := &http.Transport{
		DisableCompression: true, ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 90 * time.Second,
		MaxIdleConns: 128, MaxIdleConnsPerHost: 32,
	}
	if template != nil {
		if template.Timeout > 0 {
			timeout = template.Timeout
		}
		if src, ok := template.Transport.(*http.Transport); ok && src != nil {
			t.ResponseHeaderTimeout = src.ResponseHeaderTimeout
			t.MaxResponseHeaderBytes = src.MaxResponseHeaderBytes
			t.MaxConnsPerHost = src.MaxConnsPerHost
		}
	}
	d := net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	private := t.Clone()
	private.DialContext = d.DialContext
	publicDialer := net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: checkDirectIP}
	t.DialContext = publicDialer.DialContext
	return &http.Client{
		Timeout:       timeout,
		Transport:     &directTransport{base: directBase(trustedBase), localMapping: localMapping, public: t, trusted: private},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
