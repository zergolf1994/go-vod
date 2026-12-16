package config

import (
	"fmt"
	"regexp"
	"strings"
)

// URLConfig controls the public spelling of the C request grammar. Names use
// protocol.canonical-prefix keys; parameters use canonical path parameter names.
type URLConfig struct {
	Names          map[string]string `json:"names"`
	Parameters     map[string]string `json:"parameters"`
	MultiURISuffix string            `json:"multi_uri_suffix"`
	Absolute       map[string]bool   `json:"absolute"`
}

var URLNames = map[string][]string{
	"hls":  {"master", "index", "iframes", "iframe", "seg", "init", "encryption"},
	"dash": {"manifest", "init", "fragment", "sub"},
	"hds":  {"manifest", "frag", "bootstrap"},
	"mss":  {"manifest"}, "thumb": {"thumb"}, "sprite": {"sprite"}, "volume_map": {"volume_map"},
}
var URLParameters = []string{"clipFrom", "clipTo", "tracks", "shift", "speed", "lang"}
var safeURLName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

func (c URLConfig) Name(protocol, canonical string) string {
	if s := c.Names[protocol+"."+canonical]; s != "" {
		return s
	}
	return canonical
}
func (c URLConfig) IsAbsolute(protocol, base string) bool {
	key := protocol
	if protocol == "hls" {
		key += "." + base
	}
	if value, ok := c.Absolute[key]; ok {
		return value
	}
	return protocol == "dash" || (protocol == "hls" && (base == "master" || base == "index"))
}
func (c URLConfig) Validate() error {
	known := map[string]bool{}
	for proto, names := range URLNames {
		seen := map[string]bool{}
		for _, canonical := range names {
			key := proto + "." + canonical
			known[key] = true
			name := c.Name(proto, canonical)
			if !safeURLName.MatchString(name) || seen[name] {
				return fmt.Errorf("invalid or duplicate URL prefix %q", key)
			}
			seen[name] = true
		}
	}
	for key := range c.Names {
		if !known[key] {
			return fmt.Errorf("unknown URL name %q", key)
		}
	}
	seen := map[string]bool{}
	for _, param := range URLParameters {
		name := c.Parameters[param]
		if name == "" {
			name = param
		}
		if !safeURLName.MatchString(name) || seen[name] {
			return fmt.Errorf("invalid or duplicate URL parameter %q", param)
		}
		seen[name] = true
	}
	for key := range c.Parameters {
		if !strings.Contains("|clipFrom|clipTo|tracks|shift|speed|lang|", "|"+key+"|") {
			return fmt.Errorf("unknown URL parameter %q", key)
		}
	}
	if c.MultiURISuffix != "" && (!strings.HasPrefix(c.MultiURISuffix, ".") || !safeURLName.MatchString("x"+c.MultiURISuffix)) {
		return fmt.Errorf("invalid multi_uri_suffix")
	}
	for key := range c.Absolute {
		if key != "hls.master" && key != "hls.index" && key != "hls.iframes" && key != "dash" && key != "hds" {
			return fmt.Errorf("unknown absolute URL switch %q", key)
		}
	}
	return nil
}
