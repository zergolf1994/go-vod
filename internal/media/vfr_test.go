package media

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVFRBFrameSourceMatchesDemuxer(t *testing.T) {
	if testing.Short() {
		t.Skip("external fixture integration")
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}
	path := filepath.Join(t.TempDir(), "vfr.mp4")
	args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30:duration=1.8", "-vf", "select='if(lt(t,0.9),not(mod(n,2)),not(mod(n,3)))'", "-fps_mode", "vfr", "-c:v", "libx264", "-g", "7", "-bf", "2", "-movflags", "+faststart", path}
	if b, err := exec.Command(ff, args...).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, b)
	}
	b, err := exec.Command(probe, "-v", "error", "-select_streams", "v:0", "-show_packets", "-show_entries", "packet=pts,dts,size,flags", "-of", "json", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Packets []struct {
			PTS, DTS int64
			Size     string
			Flags    string
		}
	}
	if err = json.Unmarshal(b, &reference); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, err := Parse(f, st.Size(), ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	track := m.Tracks[0]
	if len(track.Samples) != len(reference.Packets) {
		t.Fatalf("packet counts: %d vs%d", len(track.Samples), len(reference.Packets))
	}
	durations := map[uint32]bool{}
	reordered := false
	for i, s := range track.Samples {
		p := reference.Packets[i]
		if s.PTS != p.PTS || s.DTS != p.DTS || s.Keyframe != strings.Contains(p.Flags, "K") {
			t.Fatalf("packet%d: %+v reference%+v", i, s, p)
		}
		durations[s.Duration] = true
		reordered = reordered || s.PTS != s.DTS
	}
	if len(durations) < 2 || !reordered {
		t.Fatalf("fixture lacks VFR or B frames: durations%v", durations)
	}
	legacy, err := Parse(f, st.Size(), ParseOptions{LegacyTiming: true})
	if err != nil {
		t.Fatal(err)
	}
	clipped, err := Clip(legacy, 300, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if len(clipped.Tracks[0].Samples) == 0 || !clipped.Tracks[0].Samples[0].Keyframe || clipped.Tracks[0].InitialPTSDelay != legacy.Tracks[0].InitialPTSDelay {
		t.Fatal("clip lost random access or initial composition delay")
	}
}
