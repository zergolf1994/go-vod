package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go-vod/internal/config"
	"go-vod/internal/drm"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestPerSequenceDRMKeysAndSingleKeyPolicy(t *testing.T) {
	root := fixture(t)
	set := mapping.Set{ID: "asset /?", Sequences: []mapping.Sequence{{ID: "alpha", Clips: []mapping.Clip{{Type: "source", Path: "av.mp4"}}}, {ID: "beta", Bitrate: map[string]uint64{"v": 220000, "a": 140000}, Clips: []mapping.Clip{{Type: "source", Path: "av.mp4"}}}}}
	data, _ := json.Marshal(set)
	if err := os.WriteFile(filepath.Join(root, "list.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	keys := map[string]drm.Info{}
	for i, id := range []string{"alpha", "beta"} {
		keys[id] = drm.Info{KeyID: bytes.Repeat([]byte{byte(i + 1)}, 16), Key: bytes.Repeat([]byte{byte(i + 11)}, 16), IV: bytes.Repeat([]byte{byte(i + 21)}, 16), PSSH: []drm.PSSH{{UUID: "edef8ba9-79d6-4ace-a3c8-27dcd51d21ed", Data: []byte("license-" + id)}}}
	}
	var mu sync.Mutex
	counts := map[string]int{}
	license := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/keys/")
		if r.URL.Query().Get("source") != "list.json" || r.URL.Query().Get("set") != "asset /?" {
			t.Error("wrong DRM variable context", r.URL.String())
		}
		mu.Lock()
		info, ok := keys[id]
		if !ok {
			mu.Unlock()
			http.NotFound(w, r)
			return
		}
		counts[id]++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode([]drm.Info{info})
	}))
	defer license.Close()
	c := config.Defaults()
	c.Mode = "mapped"
	c.MappingURL = root
	c.MediaRoot = root
	c.SegmentDurationMS = 1000
	c.AlignKeyframes = true
	c.ManifestDurations = "accurate"
	c.ClearLeadSegments = 0
	c.EncryptionMethod = "sample-aes-cenc"
	c.DRMURL = license.URL + "/keys/$vod_sequence_id?source=$vod_suburi&set=$vod_set_id"
	s := serverFor(t, c)
	mpd, _ := get(t, s, "/dash/list.json/manifest.mpd")
	for _, id := range []string{"alpha", "beta"} {
		kid := keys[id].KeyID
		uuid := fmt.Sprintf("%x-%x-%x-%x-%x", kid[:4], kid[4:6], kid[6:8], kid[8:10], kid[10:])
		if !strings.Contains(string(mpd), uuid) {
			t.Fatal("missing sequence KID", uuid, string(mpd))
		}
		at := strings.Index(string(mpd), uuid)
		end := strings.Index(string(mpd)[at:], "</AdaptationSet>")
		group := string(mpd)[at : at+end]
		pssh, _ := drm.PSSHBox(keys[id].PSSH[0])
		if !strings.Contains(group, base64.StdEncoding.EncodeToString(pssh)) {
			t.Fatal("wrong per-sequence PSSH", id)
		}
		key, _ := get(t, s, "/hls/list.json/encryption-s"+id+".key")
		if !bytes.Equal(key, keys[id].Key) {
			t.Fatal("wrong key endpoint", id)
		}
		init, _ := get(t, s, "/dash/list.json/init-s"+id+"-v1-x3.mp4")
		fragment, _ := get(t, s, "/dash/list.json/fragment-1-s"+id+"-v1-x3.m4s")
		joined := append(append([]byte(nil), init...), fragment...)
		movie, err := media.Parse(bytes.NewReader(joined), int64(len(joined)), media.ParseOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if movie.Tracks[0].Encryption == nil || !bytes.Equal(movie.Tracks[0].Encryption.KeyID, kid) {
			t.Fatal("wrong initialization KID", id)
		}
		clear, err := drm.DecryptMovie(movie, keys[id].Key)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := clear.Tracks[0].ReadSample(clear.Tracks[0].Samples[0])
		if err != nil {
			t.Fatal(err)
		}
		original, err := os.ReadFile(filepath.Join(root, "av.mp4"))
		if err != nil {
			t.Fatal(err)
		}
		source, err := media.Parse(bytes.NewReader(original), int64(len(original)), media.ParseOptions{LegacyTiming: true})
		if err != nil {
			t.Fatal(err)
		}
		want, err := source.Tracks[0].ReadSample(source.Tracks[0].Samples[0])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(plain, want) {
			t.Fatal("fragment was encrypted with wrong sequence key", id, hex.EncodeToString(plain[:min(16, len(plain))]))
		}
	}
	mu.Lock()
	if counts["alpha"] != 1 || counts["beta"] != 1 {
		t.Error("DRM cache calls", counts)
	}
	mu.Unlock()
	// A single-key deployment shares the original first sequence even when a
	// rendition is requested by itself; key URLs and the master stay consistent.
	c.DRMSingleKey = true
	single := serverFor(t, c)
	key, _ := get(t, single, "/hls/list.json/encryption-sbeta.key")
	if !bytes.Equal(key, keys["alpha"].Key) {
		t.Fatal("single key did not use original first sequence")
	}
	manifest, _ := get(t, single, "/dash/list.json/manifest.mpd")
	if strings.Contains(string(manifest), "02020202-0202-0202-0202-020202020202") {
		t.Fatal("single-key manifest retained second KID")
	}
	c.DASHInitPSSH = false
	withoutPSSH := serverFor(t, c)
	init, _ := get(t, withoutPSSH, "/dash/list.json/init-salpha-v1-x3.mp4")
	if bytes.Contains(init, []byte("pssh")) {
		t.Fatal("dash_init_pssh=false ignored")
	}
	mpdOnly, _ := get(t, withoutPSSH, "/dash/list.json/manifest.mpd")
	if !strings.Contains(string(mpdOnly), "<cenc:pssh>") {
		t.Fatal("init PSSH switch removed manifest license signaling")
	}
	c.DRMSingleKey = false
	c.DRMCacheTTLSeconds = 0
	rotating := serverFor(t, c)
	before, _ := get(t, rotating, "/dash/list.json/fragment-1-salpha-v1-x3.m4s")
	mu.Lock()
	changed := keys["alpha"]
	changed.Key = bytes.Repeat([]byte{99}, 16)
	keys["alpha"] = changed
	mu.Unlock()
	after, _ := get(t, rotating, "/dash/list.json/fragment-1-salpha-v1-x3.m4s")
	if bytes.Equal(before, after) {
		t.Fatal("response cache ignored rotated DRM key")
	}
}
