package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// A single substitution pass prevents user input containing '$' from being
// interpreted as another variable. No variables may determine the authority.
var redirectVariable = regexp.MustCompile(`\$(?:[a-zA-Z_][a-zA-Z_0-9]*|\{[a-zA-Z_][a-zA-Z_0-9]*\})?`)

func ValidateRedirectURL(v string) error {
	if v == "" {
		return nil
	}
	_, err := ExpandRedirectURL(v, &url.URL{Path: "/segment"}, nil)
	if err != nil {
		return fmt.Errorf("vod_redirect_segments_url: %w", err)
	}
	return nil
}

// ExpandRedirectURL escapes identifiers for their component. In the path,
// $uri and $request_uri preserve slashes. Only $request_uri carries the
// original query string, so there it must terminate the entire template.
func ExpandRedirectURL(v string, request *url.URL, values map[string]string) (string, error) {
	const maxLocation = 16 << 10
	if len(v) > maxLocation {
		return "", errors.New("redirect exceeds 16 KiB")
	}
	var out strings.Builder
	queryStart := strings.IndexByte(v, '?')
	authorityEnd := 0
	if scheme, rest, ok := strings.Cut(v, "://"); ok && (scheme == "http" || scheme == "https") {
		authorityEnd = len(scheme) + 3 + len(rest)
		if i := strings.IndexAny(rest, "/?"); i >= 0 {
			authorityEnd = len(scheme) + 3 + i
		}
	} else if !strings.HasPrefix(v, "/") {
		return "", errors.New("expected a fixed HTTP(S) origin or an absolute path")
	}
	n := 0
	for _, pos := range redirectVariable.FindAllStringIndex(v, -1) {
		out.WriteString(v[n:pos[0]])
		n = pos[1]
		name := strings.Trim(v[pos[0]+1:n], "{}")
		query := queryStart >= 0 && pos[0] > queryStart
		var value string
		switch name {
		case "uri", "request_uri":
			value = request.EscapedPath()
			if name == "request_uri" {
				if !query && n != len(v) {
					return "", errors.New("$request_uri must end the redirect path or be used in a query value")
				}
				if request.RawQuery != "" || request.ForceQuery {
					value += "?" + request.RawQuery
				}
			}
			if !strings.HasPrefix(value, "/") {
				return "", errors.New("invalid request path")
			}
		case "vod_suburi", "vod_set_id", "vod_sequence_id", "vod_sequence_index", "vod_request_params", "vod_dynamic_mapping":
			if pos[0] < authorityEnd {
				return "", errors.New("redirect host must be constant")
			}
			value = values[name]
			if values == nil {
				value = "example"
			}
			if !query {
				value = url.PathEscape(value)
			}
		default:
			return "", fmt.Errorf("unsupported variable %q", v[pos[0]:n])
		}
		if query {
			value = url.QueryEscape(value)
		}
		if out.Len()+len(value) > maxLocation {
			return "", errors.New("redirect exceeds 16 KiB")
		}
		out.WriteString(value)
	}
	out.WriteString(v[n:])
	target := out.String()
	if len(target) > maxLocation {
		return "", errors.New("redirect exceeds 16 KiB")
	}
	u, err := url.Parse(target)
	if err != nil || u.User != nil || strings.ContainsAny(target, "#\\ \r\n\t") || strings.ContainsAny(u.Path, "\\\r\n\x00") {
		return "", errors.New("invalid redirect URL")
	}
	if authorityEnd > 0 {
		if u.Hostname() == "" || strings.ContainsAny(u.Host, "$%") || (u.Scheme != "http" && u.Scheme != "https") {
			return "", errors.New("invalid redirect origin")
		}
	} else if u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "", errors.New("redirect path must start with a single slash")
	}
	return target, nil
}
