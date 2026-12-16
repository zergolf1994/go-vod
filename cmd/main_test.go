package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Start the CLI in a child so flag parsing, working-directory changes and
// signal handlers cannot affect the parent test process.
func TestMain(m *testing.M) {
	if os.Getenv("GO_VOD_TEST_CLI") == "1" {
		os.Exit(run())
	}
	os.Exit(m.Run())
}

func writeCLIFile(t *testing.T, dir, name string, data []byte, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func cliFixture(t *testing.T) (exe, cwd string) {
	t.Helper()
	name, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	// Never create config.json alongside the original executable.
	return writeCLIFile(t, t.TempDir(), filepath.Base(name), data, 0700), t.TempDir()
}

func cliCommand(ctx context.Context, exe, cwd string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = cwd
	// Do not pick up the operator's PORT, VOD_MODE, log paths or credentials.
	cmd.Env = []string{"GO_VOD_TEST_CLI=1"}
	return cmd
}

func checkCLI(t *testing.T, exe, cwd string, code int, contains string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := cliCommand(ctx, exe, cwd, args...)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code || !strings.Contains(string(out), contains) {
		t.Fatalf("CLI %v expected exit %d with %q, got %v: %s", args, code, contains, err, out)
	}
}

func TestCLIConfigDiscovery(t *testing.T) {
	exe, cwd := cliFixture(t)
	writeCLIFile(t, cwd, "config.json", []byte("{\"vod_mode\":\"local\",\"locations\":[{\"location\":\"/vod/\",\"vod\":\"hls\"}]}"), 0600)
	checkCLI(t, exe, cwd, 0, "mode=local, locations=1", "--check")

	// A bad sibling file must win over the working directory and fail loudly.
	writeCLIFile(t, filepath.Dir(exe), "config.json", []byte("{\"unknown_option\":true}"), 0600)
	checkCLI(t, exe, cwd, 1, "unknown_option", "--check")
	checkCLI(t, exe, cwd, 0, "mode=local, locations=1", "--config", "config.json", "--check")
	checkCLI(t, exe, cwd, 0, fmt.Sprintf("go-vod %s (%s)", version, commit), "--version")
}

func TestCLIRejectsRemovedSegmentCache(t *testing.T) {
	exe, cwd := cliFixture(t)
	cfg := []byte(`{"segment_disk_cache_dir":"./segments","segment_disk_cache_bytes":1000000}`)
	writeCLIFile(t, cwd, "config.json", cfg, 0600)
	checkCLI(t, exe, cwd, 1, "unknown field", "--config", "config.json", "--check")
	if _, err := os.Stat(filepath.Join(cwd, "segments")); !os.IsNotExist(err) {
		t.Fatal("obsolete configuration created a directory")
	}
}
func TestCLIBuildDirectory(t *testing.T) {
	exe, cwd := cliFixture(t)
	root := filepath.Dir(exe)
	out := filepath.Join(root, ".build")
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(out, filepath.Base(exe))
	if err := os.Rename(exe, bin); err != nil {
		t.Fatal(err)
	}
	writeCLIFile(t, root, "config.json", []byte(`{"bad_parent_setting":true}`), 0600)
	writeCLIFile(t, out, "config.json", []byte(`{"vod_mode":"local","locations":[{"location":"/hls/","vod":"hls"}]}`), 0600)
	writeCLIFile(t, cwd, "config.json", []byte(`{"bad_setting":true}`), 0600)
	checkCLI(t, bin, out, 0, "mode=local, locations=1", "--check")
	checkCLI(t, bin, cwd, 0, "mode=local, locations=1", "--check")
	writeCLIFile(t, out, "config.json", []byte(`{"vod_mode":"local"}`), 0600)
	checkCLI(t, bin, cwd, 0, "mode=local, locations=0", "--check")
}

func TestCLITLSHealth(t *testing.T) {
	exe, cwd := cliFixture(t)
	dir := filepath.Dir(exe)
	// Reuse httptest's certificate, pinned client and ephemeral loopback
	// address. Close the fixture before starting the real VOD listener.
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	addr := fixture.Listener.Addr().String()
	pair := fixture.TLS.Certificates[0]
	client := fixture.Client()
	fixture.Close()
	defer client.CloseIdleConnections()
	client.Timeout = time.Second
	cfg := fmt.Sprintf("{\"listen\":%q,\"tls_cert_file\":\"server.crt\",\"tls_key_file\":\"server.key\"}", addr)
	writeCLIFile(t, dir, "config.json", []byte(cfg), 0600)
	checkCLI(t, exe, cwd, 1, "invalid TLS certificate or key", "--check")

	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	writeCLIFile(t, dir, "server.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0600)
	writeCLIFile(t, dir, "server.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600)
	checkCLI(t, exe, cwd, 0, "tls=true", "--check")

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := cliCommand(ctx, exe, cwd)
	var logs bytes.Buffer
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		<-done
		if t.Failed() {
			t.Log(logs.String())
		}
	}()

	for {
		resp, err := client.Get("https://" + addr + "/healthz")
		if err == nil {
			data, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil || resp.StatusCode != http.StatusOK || string(data) != "ok\n" || resp.TLS == nil || resp.TLS.Version < tls.VersionTLS12 {
				t.Fatalf("TLS health: status %d body %q error %v", resp.StatusCode, data, readErr)
			}
			return
		}
		select {
		case <-done:
			t.Fatalf("VOD listener stopped before health check succeeded: %v", err)
		case <-ctx.Done():
			t.Fatalf("timed out waiting for TLS listener: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}
