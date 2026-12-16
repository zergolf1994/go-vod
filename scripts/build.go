//go:build ignore

// Run with go run scripts/build.go [-version vX.Y.Z] [-commit SHA].
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

func main() {
	version := flag.String("version", "0.2.3", "release version")
	commit := flag.String("commit", "unknown", "source commit")
	flag.Parse()
	if err := build(*version, *commit); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

const exampleConfig = "configs/standalone.example.json"

// The local executable sits one directory below the source project's media.
// Seed a fresh config only once. A release always gets the portable example.
func seedConfig(output string) error {
	data, err := os.ReadFile(exampleConfig)
	if err != nil {
		return err
	}
	local := strings.NewReplacer(`"./media"`, `"../media"`, `"./mappings"`, `"../mappings"`).Replace(string(data))
	name := filepath.Join(output, "config.json")
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		st, statErr := os.Stat(name)
		if statErr != nil {
			return statErr
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%s must be a regular file", name)
		}
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(local)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// The Linux installer uses stable names for both latest and pinned releases.
// Copy the exact executable archived below, without compiling a second time.
func releaseFile(dir, name, src string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if name == "install.sh" || name == "install.txt" {
		data = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
	}
	return os.WriteFile(filepath.Join(dir, name), data, mode)
}

func build(version, commit string) error {
	if strings.ContainsAny(version+commit, " \t\r\n/\\") {
		return fmt.Errorf("invalid version or commit")
	}
	const output = ".build"
	release := filepath.Join(output, "release")
	if err := os.MkdirAll(release, 0755); err != nil {
		return err
	}
	// Persist the host executable, its editable config and the release archives.
	// Work in a unique subdirectory so failed builds never clean user files.
	scratch, err := os.MkdirTemp(output, "build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	var host string
	for name, src := range map[string]string{"config.json": exampleConfig, "install.sh": "install.sh", "install.txt": "docs/install.th.md"} {
		mode := os.FileMode(0644)
		if name == "install.sh" {
			mode = 0755
		}
		if err := releaseFile(scratch, name, src, mode); err != nil {
			return err
		}
	}
	for _, system := range []string{"linux", "windows", "darwin"} {
		for _, arch := range []string{"amd64", "arm64"} {
			name := "go-vod-" + version + "-" + system + "-" + arch
			binary := "go-vod"
			if system == "windows" {
				binary += ".exe"
			}
			stage := filepath.Join(scratch, name)
			if err := os.MkdirAll(stage, 0755); err != nil {
				return err
			}
			out := filepath.Join(stage, binary)
			cmd := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w -X main.version="+version+" -X main.commit="+commit, "-o", out, "./cmd")
			env := []string{}
			for _, v := range os.Environ() {
				if !strings.HasPrefix(v, "GOOS=") && !strings.HasPrefix(v, "GOARCH=") && !strings.HasPrefix(v, "CGO_ENABLED=") {
					env = append(env, v)
				}
			}
			cmd.Env = append(env, "GOOS="+system, "GOARCH="+arch, "CGO_ENABLED=0")
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			fmt.Println("Building", system, arch)
			if err := cmd.Run(); err != nil {
				return err
			}
			if system == "linux" {
				asset := "linux"
				if arch == "arm64" {
					asset = "linux-arm64"
				}
				if err := releaseFile(scratch, asset, out, 0755); err != nil {
					return err
				}
			}
			if system == runtime.GOOS && arch == runtime.GOARCH {
				host = out
				check := exec.Command(out, "--version")
				check.Stdout = os.Stdout
				check.Stderr = os.Stderr
				if err := check.Run(); err != nil {
					return err
				}
			}
			files := map[string]string{binary: out, "README.md": "README.md", "LICENSE": "LICENSE", "NOTICE": "NOTICE", "THIRD_PARTY_NOTICES": "THIRD_PARTY_NOTICES", "install.sh": filepath.Join(scratch, "install.sh"), "install.txt": filepath.Join(scratch, "install.txt"), "config.json": exampleConfig, ".env.example": ".env.example"}
			if err := filepath.WalkDir("docs", func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() {
					files[filepath.ToSlash(p)] = p
				}
				return nil
			}); err != nil {
				return err
			}
			ext := ".tar.gz"
			if system == "windows" {
				ext = ".zip"
			}
			archive := filepath.Join(scratch, name+ext)
			if err := pack(archive, files, system == "windows"); err != nil {
				return err
			}
		}
	}
	assets, err := os.ReadDir(scratch)
	if err != nil {
		return err
	}
	var sums []string
	for _, file := range assets {
		if file.IsDir() {
			continue
		}
		f, err := os.Open(filepath.Join(scratch, file.Name()))
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		sums = append(sums, hex.EncodeToString(h.Sum(nil))+"  "+file.Name())
	}
	if err := os.WriteFile(filepath.Join(scratch, "SHA256SUMS"), []byte(strings.Join(sums, "\n")+"\n"), 0644); err != nil {
		return err
	}
	if host != "" {
		if err := seedConfig(output); err != nil {
			return err
		}
		native := filepath.Join(output, filepath.Base(host))
		if err := os.Rename(host, native); err != nil {
			return fmt.Errorf("install %s: %w", native, err)
		}
		fmt.Println("Executable", native)
	}
	entries, err := os.ReadDir(scratch)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if err := os.Rename(filepath.Join(scratch, entry.Name()), filepath.Join(release, entry.Name())); err != nil {
			return err
		}
	}
	fmt.Println("Release files and SHA256SUMS", release)
	return nil
}
func pack(name string, files map[string]string, isZip bool) error {
	f, e := os.Create(name)
	if e != nil {
		return e
	}
	defer f.Close()
	keys := []string{}
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if isZip {
		z := zip.NewWriter(f)
		for _, k := range keys {
			b, e := os.ReadFile(files[k])
			if e != nil {
				return e
			}
			h := &zip.FileHeader{Name: k, Method: zip.Deflate}
			h.SetModTime(time.Unix(0, 0))
			h.SetMode(0644)
			if k == "go-vod.exe" || strings.HasSuffix(k, ".sh") {
				h.SetMode(0755)
			}
			w, e := z.CreateHeader(h)
			if e != nil {
				return e
			}
			if _, e = w.Write(b); e != nil {
				return e
			}
		}
		return z.Close()
	}
	g := gzip.NewWriter(f)
	t := tar.NewWriter(g)
	for _, k := range keys {
		b, e := os.ReadFile(files[k])
		if e != nil {
			return e
		}
		mode := int64(0644)
		if strings.HasSuffix(k, ".sh") {
			b = []byte(strings.ReplaceAll(string(b), "\r\n", "\n"))
		}
		if k == "go-vod" || strings.HasSuffix(k, ".sh") {
			mode = 0755
		}
		if e = t.WriteHeader(&tar.Header{Name: k, Mode: mode, Size: int64(len(b)), ModTime: time.Unix(0, 0)}); e != nil {
			return e
		}
		if _, e = t.Write(b); e != nil {
			return e
		}
	}
	if e = t.Close(); e != nil {
		return e
	}
	return g.Close()
}
