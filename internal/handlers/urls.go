package handlers

import (
	"bytes"
	"encoding/xml"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"

	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/services"
)

func prefixMatch(name, prefix string) bool {
	return name == prefix || strings.HasPrefix(name, prefix+"-") || strings.HasPrefix(name, prefix+".")
}
func (s *Server) parseRequest(raw string) (mapping.Request, error) {
	p := strings.Split(raw, "/")
	proto := ""
	if len(p) > 1 {
		proto = p[1]
	}
	c := s.Engine.Config.URLs
	for i := 2; i < len(p)-1; i++ {
		for _, canonical := range config.URLParameters {
			if alias := c.Parameters[canonical]; alias != "" && p[i] == alias {
				p[i] = canonical
				i++
				break
			}
		}
		if i < len(p)-1 && c.MultiURISuffix != "" && strings.HasSuffix(p[i], c.MultiURISuffix) {
			p[i] = strings.TrimSuffix(p[i], c.MultiURISuffix) + ".urlset"
		}
	}
	if len(p) > 2 {
		names := append([]string(nil), config.URLNames[proto]...)
		sort.Slice(names, func(i, j int) bool { return len(c.Name(proto, names[i])) > len(c.Name(proto, names[j])) })
		for _, canonical := range names {
			alias := c.Name(proto, canonical)
			if prefixMatch(p[len(p)-1], alias) {
				p[len(p)-1] = canonical + strings.TrimPrefix(p[len(p)-1], alias)
				break
			}
		}
	}
	return mapping.ParseRequest(strings.Join(p, "/"))
}
func (s *Server) manifestBase(r *http.Request, req mapping.Request) string {
	// Some DASH clients resolve relative fragments against the pre-redirect URL.
	// Keep the opaque source directory in the MPD regardless of the client's base.
	if req.DirectURL != "" && req.Protocol == "dash" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		return scheme + "://" + r.Host + path.Dir(r.URL.EscapedPath()) + "/"
	}
	if req.Friendly || req.DirectURL != "" || !s.Engine.Config.URLs.IsAbsolute(req.Protocol, req.Base) {
		return ""
	}
	if s.Engine.Config.BaseURL != "" {
		return s.Engine.Config.BaseURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + path.Dir(r.URL.EscapedPath()) + "/"
}
func (s *Server) rewriteURI(protocol, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || strings.HasSuffix(u.Path, "/") {
		return raw
	}
	file := path.Base(u.Path)
	for _, canonical := range config.URLNames[protocol] {
		if prefixMatch(file, canonical) {
			if protocol == "hls" && canonical == "encryption" && s.Engine.Config.EncryptionKeyURI != "" {
				return raw
			}
			name := s.Engine.Config.URLs.Name(protocol, canonical)
			if name == canonical {
				return raw
			}
			u.Path = strings.TrimSuffix(u.Path, file) + name + strings.TrimPrefix(file, canonical)
			u.RawPath = ""
			return u.String()
		}
	}
	return raw
}

var hlsURI = regexp.MustCompile(`URI="([^"]*)"`)
var xmlURI = regexp.MustCompile(`\b(?:media|initialization|url|href|src)="([^"]*)"`)

func (s *Server) rewriteResponse(req mapping.Request, response services.Response) services.Response {
	if len(s.Engine.Config.URLs.Names) == 0 {
		return response
	}
	text := string(response.Body)
	switch {
	case strings.Contains(response.ContentType, "mpegurl"), req.Protocol == "sprite" && strings.HasSuffix(req.File, ".vtt"):
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			if strings.HasPrefix(line, "#") {
				lines[i] = hlsURI.ReplaceAllStringFunc(line, func(v string) string { return "URI=\"" + s.rewriteURI(req.Protocol, v[5:len(v)-1]) + "\"" })
			} else if line != "" && (strings.Contains(line, ".m3u8") || strings.Contains(line, ".ts") || strings.Contains(line, ".m4s") || strings.Contains(line, ".jpg") || strings.Contains(line, ".vtt")) {
				lines[i] = s.rewriteURI(req.Protocol, line)
			}
		}
		text = strings.Join(lines, "\n")
	case strings.Contains(response.ContentType, "xml"), strings.Contains(response.ContentType, "dash"), response.ContentType == "video/f4m":
		text = xmlURI.ReplaceAllStringFunc(text, func(v string) string {
			key, value, _ := strings.Cut(v, "=")
			raw := html.UnescapeString(value[1 : len(value)-1])
			mapped := s.rewriteURI(req.Protocol, raw)
			var escaped bytes.Buffer
			_ = xml.EscapeText(&escaped, []byte(mapped))
			return key + "=\"" + escaped.String() + "\""
		})
	default:
		return response
	}
	response.Body = []byte(text)
	return response
}
