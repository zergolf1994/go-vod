package handlers

import (
	"bytes"
	"path"
	"regexp"
	"strings"

	"go-vod/internal/mapping"
)

var (
	friendlySlug    = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	friendlyFile    = regexp.MustCompile(`^[a-zA-Z0-9_.~-]+$`)
	friendlySegment = regexp.MustCompile(`^v-([1-9][0-9]*)\.jpeg$`)
	muxedSegment    = regexp.MustCompile(`^seg-([1-9][0-9]*)-v1-a1\.ts$`)
)

// friendlyPath is only used by the opt-in mapped HLS listener. Accept a single
// slug and the HLS filenames returned by the muxer, including alternate tracks.
func friendlyPath(raw string) (string, bool) {
	p, ok := strings.CutPrefix(raw, "/")
	slug, file, found := strings.Cut(p, "/")
	slug = strings.TrimSuffix(slug, ".json")
	if !ok || !found || !friendlySlug.MatchString(slug) || !friendlyFile.MatchString(file) {
		return "", false
	}
	if strings.HasPrefix(file, "thumb-") && (strings.HasSuffix(file, ".jpg") || strings.HasSuffix(file, ".jpeg")) {
		canonical := "/thumb/" + slug + ".json/" + file
		if _, err := mapping.ParseRequest(canonical); err == nil {
			return canonical, true
		}
		return "", false
	}
	switch file {
	case "playlist.m3u8":
		file = "master.m3u8"
	case "video.m3u8":
		file = "index-v1-a1.m3u8"
	default:
		if m := friendlySegment.FindStringSubmatch(file); m != nil {
			file = "seg-" + m[1] + "-v1-a1.ts"
		}
	}

	canonical := "/hls/" + slug + ".json/" + file
	req, err := mapping.ParseRequest(canonical)
	if err != nil {
		return "", false
	}
	// The canonical parser checks selectors and numbers but allows arbitrary
	// extensions. Match each endpoint to the extensions it actually emits.
	switch req.Base + path.Ext(file) {
	case "master.m3u8", "index.m3u8", "iframes.m3u8", "iframe.m4s", "iframe.ts", "init.mp4",
		"seg.ts", "seg.m4s", "seg.vtt", "encryption.key":
		return canonical, true
	}
	return "", false
}

// friendlyPlaylist rewrites only the default muxed track's URI lines. Keep
// tags, URL prefixes, query strings, fragments and line endings byte-for-byte.
func friendlyPlaylist(body []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(body))
	for line := range bytes.Lines(body) {
		if line[0] == '#' {
			out.Write(line)
			continue
		}
		end := bytes.IndexAny(line, "?#\r\n")
		if end < 0 {
			end = len(line)
		}
		start := bytes.LastIndexByte(line[:end], '/') + 1
		name := line[start:end]
		out.Write(line[:start])
		if string(name) == "index-v1-a1.m3u8" {
			out.WriteString("video.m3u8")
		} else if m := muxedSegment.FindSubmatch(name); m != nil {
			out.WriteString("v-")
			out.Write(m[1])
			out.WriteString(".jpeg")
		} else {
			out.Write(name)
		}
		out.Write(line[end:])
	}
	return out.Bytes()
}
