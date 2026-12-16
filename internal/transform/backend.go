// Package transform implements optional decoded-media operations using a bounded
// FFmpeg subprocess. Packaging and source reads remain in the Go process.
package transform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"go-vod/internal/media"
)

var (
	ErrUnavailable = errors.New("FFmpeg is unavailable")
	ErrLimit       = errors.New("transformation resource limit exceeded")
	ErrInvalid     = errors.New("invalid transformation request")
	ErrNotFound    = errors.New("requested media frame or sprite page not found")
)

type Config struct {
	FFmpegPath     string
	TempDir        string
	AACEncoder     string // aac (default), or explicitly configured libfdk_aac
	MaxConcurrent  int
	Timeout        time.Duration
	MaxOutputBytes int64
	MaxTempBytes   int64
	MaxPixels      int64
	MaxDurationMS  int64
	Parse          func(io.ReaderAt, int64) (*media.Movie, error)
}

type Backend struct {
	cfg   Config
	slots chan struct{}
}

func New(c Config) (*Backend, error) {
	if c.FFmpegPath == "" {
		c.FFmpegPath = "ffmpeg"
	}
	if c.AACEncoder == "" {
		c.AACEncoder = "aac"
	}
	if c.AACEncoder != "aac" && c.AACEncoder != "libfdk_aac" {
		return nil, fmt.Errorf("%w: AAC encoder", ErrInvalid)
	}
	if c.MaxConcurrent == 0 {
		c.MaxConcurrent = 2
	}
	if c.Timeout == 0 {
		c.Timeout = 2 * time.Minute
	}
	if c.MaxOutputBytes == 0 {
		c.MaxOutputBytes = 64 << 20
	}
	if c.MaxTempBytes == 0 {
		c.MaxTempBytes = 1 << 30
	}
	if c.MaxPixels == 0 {
		c.MaxPixels = 64 << 20
	}
	if c.MaxDurationMS == 0 {
		c.MaxDurationMS = 24 * 60 * 60 * 1000
	}
	if c.MaxConcurrent < 1 || c.MaxConcurrent > 256 || c.Timeout < 0 || c.MaxOutputBytes < 1 || c.MaxTempBytes < 1 || c.MaxPixels < 1 || c.MaxDurationMS < 1 {
		return nil, fmt.Errorf("%w: limits must be positive", ErrInvalid)
	}
	if c.Parse == nil {
		c.Parse = func(r io.ReaderAt, n int64) (*media.Movie, error) { return media.Parse(r, n, media.ParseOptions{}) }
	}
	return &Backend{cfg: c, slots: make(chan struct{}, c.MaxConcurrent)}, nil
}

// Check checks the executable and configured encoder without requiring source media.
// Enabled transforms fail startup if any required capability is missing.
func (b *Backend) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, check := range []struct {
		flag  string
		names []string
	}{
		{"-encoders", []string{b.cfg.AACEncoder, "mjpeg", "rawvideo", "pcm_f32le"}},
		{"-filters", []string{"scale", "select", "format", "split", "aformat", "asplit", "atempo", "volume", "amix", "anullsrc", "atrim", "asetpts"}},
		{"-demuxers", []string{"mov", "lavfi"}},
		{"-muxers", []string{"mp4", "image2pipe", "rawvideo", "framehash", "f32le"}},
	} {
		var out limitBuffer
		out.max = 2 << 20
		cmd := b.command(ctx, "-hide_banner", check.flag)
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrUnavailable, check.flag, err)
		}
		available := map[string]bool{}
		for _, line := range strings.Split(out.String(), "\n") {
			fields := strings.Fields(line)
			// FFmpeg 8 adds a separate 'd' device flag in format listings.
			if len(fields) > 2 && fields[1] == "d" {
				fields = append(fields[:1], fields[2:]...)
			}
			if len(fields) > 1 {
				for _, name := range strings.Split(fields[1], ",") {
					available[name] = true
				}
			}
		}
		for _, name := range check.names {
			if !available[name] {
				return fmt.Errorf("%w: %s missing %s", ErrUnavailable, check.flag, name)
			}
		}
	}
	return nil
}

func (b *Backend) begin(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, b.cfg.Timeout)
	select {
	case b.slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-b.slots
			cancel()
			return nil, nil, err
		}
		return ctx, func() { <-b.slots; cancel() }, nil
	case <-ctx.Done():
		cancel()
		return nil, nil, ctx.Err()
	}
}

func (b *Backend) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, b.cfg.FFmpegPath, args...)
	hideProcess(cmd)
	cmd.WaitDelay = 3 * time.Second
	return cmd
}

func baseArgs() []string {
	return []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1"}
}
func inputArgs(uri string) []string {
	return []string{"-protocol_whitelist", "http,tcp", "-http_proxy", "", "-f", "mov", "-i", uri}
}

func (b *Backend) run(ctx context.Context, args []string, w io.Writer, privateURL string) error {
	cmd := b.command(ctx, args...)
	var stderr cappedLog
	stderr.max = 16 << 10
	cmd.Stdout = w
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		msg := strings.TrimSpace(stderr.String())
		if privateURL != "" {
			msg = strings.ReplaceAll(msg, privateURL, "[private source]")
		}
		return fmt.Errorf("FFmpeg: %w: %s", err, msg)
	}
	return nil
}

type limitBuffer struct {
	bytes.Buffer
	max int64
}

func (w *limitBuffer) Write(p []byte) (int, error) {
	if int64(w.Len())+int64(len(p)) > w.max {
		return 0, ErrLimit
	}
	return w.Buffer.Write(p)
}

type cappedLog struct {
	bytes.Buffer
	max int
}

func (w *cappedLog) Write(p []byte) (int, error) {
	n := len(p)
	if left := w.max - w.Len(); left > 0 {
		if len(p) > left {
			p = p[:left]
		}
		_, _ = w.Buffer.Write(p)
	}
	return n, nil
}

func firstTrack(m *media.Movie, kind string) (*media.Track, error) {
	if m != nil {
		for _, t := range m.Tracks {
			if t != nil && t.Type == kind && len(t.Samples) > 0 && t.Timescale > 0 {
				return t, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: no %s track", ErrInvalid, kind)
}
func trackMovie(t *media.Track) *media.Movie {
	return &media.Movie{Timescale: t.Timescale, Duration: t.Duration, Tracks: []*media.Track{t}}
}
func trackDurationMS(t *media.Track) int64 {
	var d int64
	for _, s := range t.Samples {
		d += int64(s.Duration)
	}
	if d == 0 {
		d = t.Duration
	}
	return media.Rescale(d, t.Timescale, 1000)
}
func seconds(ms int64) string { return fmt.Sprintf("%d.%03d", ms/1000, ms%1000) }
