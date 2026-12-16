package handlers

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"

	"go-vod/internal/mapping"
	"go-vod/internal/source"
)

const (
	directPrefix = "~url-"
	maxDirectURL = 8 << 10
)

var errDirectRequest = errors.New("invalid direct media request")

func (s *Server) directCipher() (cipher.AEAD, error) {
	if !s.Engine.Config.AllowDirectURL || s.directKey == [32]byte{} {
		return nil, errDirectRequest
	}
	block, err := aes.NewCipher(s.directKey[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Direct requests start with a playlist, image, volume map or progressive MP4.
// Subsequent requests for keys, segments and init files use the issued token.
func directEntry(req mapping.Request) bool {
	switch req.Protocol {
	case "mp4", "thumb", "sprite", "volume_map":
		return true
	case "hls":
		return (req.Base == "master" || req.Base == "index" || req.Base == "iframes") && path.Ext(req.File) == ".m3u8"
	case "dash":
		return req.Base == "manifest" && path.Ext(req.File) == ".mpd"
	case "hds":
		return req.Base == "manifest" && path.Ext(req.File) == ".f4m"
	case "mss":
		return strings.EqualFold(req.Base, "manifest") && (path.Ext(req.File) == "" || path.Ext(req.File) == ".ismc")
	}
	return false
}

// Insert the token in the public path, including any location prefix. For
// progressive downloads the source is the final component, with no item.
func directPath(p, token string, progressive bool) string {
	if progressive {
		return p + "/" + token
	}
	i := strings.LastIndexByte(p, '/')
	return p[:i+1] + token + p[i:]
}

func (s *Server) directRequest(w http.ResponseWriter, r *http.Request, raw string) (string, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	values, direct := q["url"]
	if !direct && err == nil {
		return raw, true
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	reject := func() (string, bool) {
		http.Error(w, errDirectRequest.Error(), http.StatusBadRequest)
		return "", false
	}
	if err != nil || len(q) != 1 || len(values) != 1 || len(values[0]) > maxDirectURL ||
		source.ValidateDirectURL(values[0], s.Engine.Config.RemoteURL) != nil {
		return reject()
	}

	raw = strings.TrimSuffix(raw, "/")
	public := strings.TrimSuffix(r.URL.Path, "/")
	rootMP4 := r.URL.Path == "/" && raw == "/mp4"
	if !strings.HasPrefix(raw, "/") || (!rootMP4 && (!strings.HasPrefix(public, "/") ||
		path.Clean(public) != public)) || strings.ContainsAny(public, "\\%\x00\r\n") {
		return reject()
	}
	if raw == "/pd" || strings.HasPrefix(raw, "/pd/") {
		raw = "/mp4" + raw[len("/pd"):]
	}
	progressive := raw == "/mp4" || strings.HasPrefix(raw, "/mp4/")
	// Reuse the existing URL grammar and aliases. Disallow a second source,
	// .urlset or invalid options in what should be a source-less request.
	req, err := s.parseRequest(directPath(raw, directPrefix, progressive))
	if err != nil || req.Source != directPrefix || !directEntry(req) {
		return reject()
	}
	aead, err := s.directCipher()
	if err != nil {
		return reject()
	}
	// The source URL, including its signed query, is never copied into
	// manifests. Bind a token to this protocol and server lifetime.
	data := aead.Seal(nil, nil, []byte(values[0]), []byte(req.Protocol))
	token := directPrefix + base64.RawURLEncoding.EncodeToString(data)
	target := url.URL{Path: directPath(public, token, progressive)}
	w.Header().Set("Location", target.EscapedPath())
	w.WriteHeader(http.StatusTemporaryRedirect)
	return "", false
}

func (s *Server) decodeDirect(req *mapping.Request) error {
	if !strings.HasPrefix(req.Source, directPrefix) {
		for _, src := range req.Sources {
			if strings.Contains("/"+src, "/"+directPrefix) {
				return errDirectRequest
			}
		}
		return nil
	}
	if len(req.Sources) != 1 || req.Sources[0] != req.Source {
		return errDirectRequest
	}
	aead, err := s.directCipher()
	if err != nil {
		return errDirectRequest
	}
	encoded := strings.TrimPrefix(req.Source, directPrefix)
	if len(encoded) > base64.RawURLEncoding.EncodedLen(maxDirectURL+aead.Overhead()) || strings.ContainsAny(encoded, "\r\n") {
		return errDirectRequest
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return errDirectRequest
	}
	plain, err := aead.Open(nil, nil, data, []byte(req.Protocol))
	if err != nil || source.ValidateDirectURL(string(plain), s.Engine.Config.RemoteURL) != nil {
		return errDirectRequest
	}
	// Hooks and cache identity need a stable identifier, not a bearer token
	// or the caller's private origin query.
	id := sha256.Sum256(plain)
	req.DirectURL = string(plain)
	req.Source = hex.EncodeToString(id[:])
	req.Sources = []string{req.Source}
	return nil
}
