package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"go-vod/internal/source"
)

// tryFallback implements ngx_http_vod_dump_request_to_fallback: forward the
// original VOD request after a local/mapped not-found result. This is a final
// response proxy, not a second attempt to open a source media file.
func (s *Server) tryFallback(ctx context.Context, w http.ResponseWriter, r *http.Request, cause error) bool {
	c := s.Engine.Config
	if c.FallbackURL == "" || c.Mode == "remote" {
		return false
	}
	var upstream *source.HTTPError
	if !errors.Is(cause, os.ErrNotExist) && !(errors.As(cause, &upstream) && upstream.Status == http.StatusNotFound) {
		return false
	}
	header, value := c.ProxyHeaderName, c.ProxyHeaderValue
	if header == "" {
		header = "X-Kaltura-Proxy"
	}
	if value == "" {
		value = "dumpApiRequest"
	}
	if _, exists := r.Header[http.CanonicalHeaderKey(header)]; exists {
		return false
	}
	target, err := url.Parse(c.FallbackURL)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		s.fail(w, r, errors.New("invalid fallback URL"))
		return true
	}
	escaped := strings.TrimSuffix(target.EscapedPath(), "/") + "/" + strings.TrimPrefix(r.URL.EscapedPath(), "/")
	target.Path = strings.TrimSuffix(target.Path, "/") + "/" + strings.TrimPrefix(r.URL.Path, "/")
	target.RawPath = escaped
	var queries []string
	for _, query := range []string{target.RawQuery, r.URL.RawQuery, c.UpstreamExtraArgs} {
		if query != "" {
			queries = append(queries, query)
		}
	}
	target.RawQuery = strings.Join(queries, "&")
	request, err := http.NewRequestWithContext(ctx, r.Method, target.String(), nil)
	if err != nil {
		s.fail(w, r, err)
		return true
	}
	request.Header = r.Header.Clone()
	removeHopHeaders(request.Header)
	for key, val := range c.UpstreamHeaders {
		if strings.EqualFold(key, "Host") {
			request.Host = val
		} else {
			request.Header.Set(key, val)
		}
	}
	request.Header.Set(header, value)
	client := *s.Engine.Client
	// Redirects belong to the downstream response. Following one would both
	// change proxy semantics and forward configured headers to another host.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		s.fail(w, r, err)
		return true
	}
	defer response.Body.Close()
	removeHopHeaders(response.Header)
	for key, values := range response.Header {
		w.Header()[key] = append([]string(nil), values...)
	}
	w.WriteHeader(response.StatusCode)
	if r.Method != http.MethodHead {
		n, copyErr := io.Copy(w, response.Body)
		s.bytes.Add(uint64(n))
		if copyErr != nil {
			s.failures.Add(1)
			s.Log.Warn("fallback response interrupted", "error", copyErr)
		}
	}
	return true
}

func removeHopHeaders(header http.Header) {
	for _, value := range header.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			header.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "TE", "Trailer", "Transfer-Encoding", "Upgrade"} {
		header.Del(name)
	}
}
