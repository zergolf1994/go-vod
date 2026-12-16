package packager_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"github.com/asticode/go-astits"
	"go-vod/internal/drm"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/packager/dash"
	"go-vod/internal/packager/hls"
	"go-vod/internal/packager/mss"
	"io"
	"strings"
	"testing"
)

func TestSequenceSelectorsRoundTrip(t *testing.T) {
	for _, id := range []string{"audio", "1", "en_US", "a-b", "a/b", "a?b", "a#b", "a%2fb", "long-sequence-id", "ภาษาไทย"} {
		selector := packager.SequenceSelector(media.Sequence{ID: id, Index: 4}, 0)
		r, err := mapping.ParseRequest("/hls/source.mp4/index" + selector + "-a1.m3u8")
		if err != nil || !r.IncludesSequence(4, id) {
			t.Fatalf("ID %q selector %q fails round trip: %v", id, selector, err)
		}
	}
}

func TestDASHLegacyVersionTimelines(t *testing.T) {
	m := fixture(t)
	tk := m.Tracks[0]
	m.Tracks = []*media.Track{tk}
	shift := tk.DecodeTimeShift
	for i := range tk.Samples {
		tk.Samples[i].PTS += shift
		tk.Samples[i].DTS += shift
	}
	tk.DecodeTimeShift = 0
	tk.LegacyTiming = true
	seg := media.Segment{Index: 1, EndMS: 2000}
	init, err := dash.Init(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []uint32{1, 2, 3} {
		b, err := dash.Segment(context.Background(), m, seg, dash.Options{Version: version})
		if err != nil {
			t.Fatal(err)
		}
		p := bytes.Index(b, []byte("tfdt")) - 4
		clock := int64(binary.BigEndian.Uint64(b[p+12:]))
		q := bytes.Index(b, []byte("trun")) - 4
		delay := int64(int32(binary.BigEndian.Uint32(b[q+32:])))
		wantClock, wantDelay := int64(0), tk.InitialPTSDelay
		if version == 1 {
			wantClock = tk.InitialPTSDelay
		}
		if version == 3 {
			wantDelay = 0
		}
		if clock != wantClock || delay != wantDelay || (b[q+8] == 1) != (version == 3) {
			t.Fatalf("x%d clock/delay/version = %d/%d/%d, expected %d/%d", version, clock, delay, b[q+8], wantClock, wantDelay)
		}
		decode(t, append(append([]byte(nil), init...), b...), "mp4")
	}
}

func TestHLSExplicitAndImplicitIV(t *testing.T) {
	m := fixture(t)
	segments := []media.Segment{{Index: 1, EndMS: 1000}, {Index: 3, StartMS: 1000, EndMS: 2000}}
	key := bytes.Repeat([]byte{7}, 16)
	yes, no := true, false
	o := hls.Options{EncryptionMethod: "AES-128", KeyURI: "encryption.key", Key: key, OutputIV: &yes}
	playlist, err := hls.Playlist(m, segments, o)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(playlist, []byte("#EXT-X-KEY")) != 2 {
		t.Fatal("derived explicit IV must change for every segment")
	}
	for _, s := range segments {
		iv := drm.SequenceIV(uint64(s.Index))
		if !bytes.Contains(playlist, []byte("IV=0x"+hex.EncodeToString(iv))) {
			t.Fatal("missing sequence-derived IV")
		}
		encrypted, err := hls.Segment(context.Background(), m, s, o)
		if err != nil {
			t.Fatal(err)
		}
		block, _ := aes.NewCipher(key)
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(encrypted, encrypted)
		pad := int(encrypted[len(encrypted)-1])
		clear, err := hls.Segment(context.Background(), m, s, hls.Options{})
		if err != nil || pad > len(encrypted) || !bytes.Equal(encrypted[:len(encrypted)-pad], clear) {
			t.Fatal("advertised IV does not decrypt segment")
		}
	}
	o.OutputIV, o.IV = &no, bytes.Repeat([]byte{4}, 16)
	playlist, err = hls.Playlist(m, segments, o)
	if err != nil || bytes.Contains(playlist, []byte(",IV=")) {
		t.Fatal("output_iv=false must suppress IV attribute")
	}
}

func TestDASHSIDX64SizeAndVersion(t *testing.T) {
	for _, version := range []uint32{1, 3} {
		track := &media.Track{ID: 7, Type: "audio", Codec: "mp4a", Timescale: 48000, Duration: 1<<33 + 1024, Samples: []media.Sample{{DTS: 1 << 33, PTS: 1 << 33, Duration: 1024, Size: 3, Payload: &media.SamplePayload{Data: []byte{1, 2, 3}}, Keyframe: true}}}
		m := &media.Movie{Timescale: 48000, Duration: track.Duration, Tracks: []*media.Track{track}}
		seg := media.Segment{Index: 1, Timescale: 48000, Start: 1 << 33, Duration: 1024, StartMS: media.Rescale(1<<33, 48000, 1000), EndMS: media.Rescale((1<<33)+1024, 48000, 1000)}
		b, err := dash.Segment(context.Background(), m, seg, dash.Options{Version: version})
		if err != nil {
			t.Fatal(err)
		}
		stypSize := int(binary.BigEndian.Uint32(b))
		brand := string(b[8:12])
		if version == 1 && brand != "iso6" || version == 3 && brand != "msdh" {
			t.Fatal("URL version brand lost")
		}
		sidx := b[stypSize:]
		n := int(binary.BigEndian.Uint32(sidx))
		if string(sidx[4:8]) != "sidx" || n != 52 || sidx[8] != 1 || binary.BigEndian.Uint16(sidx[38:40]) != 1 {
			t.Fatal("incorrect 64-bit sidx layout/reference_count")
		}
		if binary.BigEndian.Uint64(sidx[20:28]) != 1<<33 || int(binary.BigEndian.Uint32(sidx[40:44])) != len(b)-stypSize-n {
			t.Fatal("sidx timing or referenced_size mismatch")
		}
	}
}

func TestHLSID3AndAlignPTS(t *testing.T) {
	m := fixture(t)
	for _, track := range m.Tracks {
		if track.Type == "video" {
			shift := track.DecodeTimeShift
			for i := range track.Samples {
				track.Samples[i].DTS += shift
				track.Samples[i].PTS += shift
			}
			track.DecodeTimeShift = 0
			track.LegacyTiming = true
		}
	}
	seg := media.Segment{Index: 1, EndMS: 3000}
	var videoPTS []int64
	for _, aligned := range []bool{false, true} {
		b, err := hls.Segment(context.Background(), m, seg, hls.Options{OutputID3Timestamps: true, SequenceID: "quoted\"id", TimestampBaseMS: 1700000000000, AlignPTS: aligned})
		if err != nil {
			t.Fatal(err)
		}
		d := astits.NewDemuxer(context.Background(), bytes.NewReader(b))
		found := false
		var firstVideo int64 = -1
		for {
			packet, err := d.NextData()
			if err == io.EOF || err == astits.ErrNoMorePackets {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if packet.PES == nil {
				continue
			}
			p := packet.PES
			if p.Header.StreamID >= 0xe0 && p.Header.StreamID <= 0xef && firstVideo < 0 {
				firstVideo = p.Header.OptionalHeader.PTS.Base
			}
			if p.Header.StreamID == 0xbd {
				found = true
				if !bytes.HasPrefix(p.Data, []byte{'I', 'D', '3', 4}) || !bytes.Contains(p.Data, []byte("TEXT")) || !bytes.Contains(p.Data, []byte(`"sequenceId":"quoted\"id"`)) {
					t.Fatalf("bad timed ID3: %q", p.Data)
				}
			}
		}
		if !found || firstVideo < 0 {
			t.Fatal("missing metadata or video PES")
		}
		videoPTS = append(videoPTS, firstVideo)
		decode(t, b, "ts")
	}
	var delay int64
	for _, track := range m.Tracks {
		if track.Type == "video" {
			delay = media.Rescale(track.InitialPTSDelay, track.Timescale, 90000)
		}
	}
	if delay > 9090 {
		delay = 9090
	}
	if videoPTS[0]-videoPTS[1] != delay {
		t.Fatal("align_pts did not compensate original composition delay")
	}
}

func TestManifestProtocolControls(t *testing.T) {
	a := &media.Track{ID: 1, Type: "audio", Codec: "mp4a", Timescale: 48000, Duration: 48000, Bitrate: 100000}
	b := *a
	b.ID = 2
	b.Bitrate = 101000
	b.Label = "English"
	set := &media.MediaSet{Sequences: []media.Sequence{{Movie: &media.Movie{Timescale: 1000, Duration: 1000, Tracks: []*media.Track{a}}}, {Movie: &media.Movie{Timescale: 1000, Duration: 1000, Tracks: []*media.Track{&b}}}}}
	drop := packager.DuplicateTracks(set, 4096, true)
	if !drop[a] || drop[&b] {
		t.Fatal("lost labeled rendition preference")
	}
	if len(packager.DuplicateTracks(set, 0, true)) != 0 {
		t.Fatal("threshold0 should disable duplicates")
	}
	key := bytes.Repeat([]byte{7}, 16)
	a.Encryption = &media.Encryption{Scheme: "cenc", KeyID: key}
	b.Encryption = a.Encryption
	pro := []byte("playready-object")
	pssh, err := drm.PSSHBox(drm.PSSH{UUID: "9a04f079-9840-4286-ab92-e65be0885f95", Data: pro})
	if err != nil {
		t.Fatal(err)
	}
	plans := [][]media.Segment{{{Index: 1, EndMS: 1000}}, {{Index: 1, EndMS: 1000}}}
	doc, err := dash.Manifest(set, plans, dash.Options{BaseURL: "https://media.example/video/", UseBaseURLTag: true, WritePlayReadyKID: true, DuplicateBitrateThreshold: 4096, SequencePSSH: map[int][][]byte{1: {pssh}}})
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	for _, want := range []string{"<BaseURL>https://media.example/video/</BaseURL>", "<mspr:pro>", "value=\"2.0\"", "initialization=\"init-f2-a1-x3.mp4\""} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s: %s", want, text)
		}
	}
	if strings.Count(text, "<Representation ") != 1 {
		t.Fatal("DASH duplicate was not removed")
	}
	// MP3 is a supported MSS baseline codec and needs no AAC config fixture.
	a.Encryption = nil
	b.Encryption = nil
	a.Codec = ".mp3"
	b.Codec = ".mp3"
	doc, err = mss.Manifest(set, plans, mss.Options{DuplicateBitrateThreshold: 4096})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(doc), "<QualityLevel ") != 1 || !strings.Contains(string(doc), `FourCC="WMAP"`) {
		t.Fatal("MSS duplicate/MP3 configuration")
	}
}
