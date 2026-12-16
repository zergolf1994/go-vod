package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigurationPrecedenceAndInvalidInput(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, key := range []string{"PORT", "LISTEN", "VOD_MODE", "MEDIA_ROOT", "MAPPING_URL", "REMOTE_URL", "FFMPEG_PATH", "VOD_TRANSFORMS", "LOG_PATH", "DRM_URL", "VOD_SECRET_KEY", "TEMP_DIR", "VOD_MANIFEST_DURATION_POLICY"} {
		t.Setenv(key, "")
		_ = os.Unsetenv(key)
	}
	if err := os.WriteFile(".env", []byte("PORT=18999\nMEDIA_ROOT=dotenv\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDIA_ROOT", "environment")
	file := filepath.Join("config.json")
	if err := os.WriteFile(file, []byte(`{"media_root":"json","segment_duration_ms":4000}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if c.MediaRoot != "environment" || c.Listen != "127.0.0.1:18999" || c.SegmentDurationMS != 4000 {
		t.Fatalf("precedence %+v", c)
	}
	for _, data := range []string{`{"unknown":1}`, `{} {}`, `{"segment_duration_ms":-1}`, `{"urls":{"names":{"hls.index":"bad/name"}}}`, `{"urls":{"names":{"hls.index":"master"}}}`} {
		if err = os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = Load(file); err == nil {
			t.Fatalf("accepted invalid config %s", data)
		}
	}
}
