package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildSyntheticTarGz(t *testing.T, name string, body []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(body)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func buildSyntheticZip(t *testing.T, name string, body []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func newStaticReleaseServer(t *testing.T, files map[string][]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func envWithOverrides(overrides map[string]string) []string {
	out := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		k, _, _ := strings.Cut(entry, "=")
		if _, skip := overrides[k]; skip {
			continue
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func runShellInstaller(t *testing.T, overrides map[string]string) (string, error) {
	t.Helper()
	script, err := filepath.Abs("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", script)
	cmd.Env = envWithOverrides(overrides)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestShellInstallerLatest(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell installer test runs on Linux/macOS")
	}

	asset := fmt.Sprintf("picrunch_1.2.3_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	payload := []byte("#!/bin/sh\necho fake-picrunch-1.2.3\n")
	archive, sum := buildSyntheticTarGz(t, "picrunch", payload)
	checksums := fmt.Sprintf("0000000000000000000000000000000000000000000000000000000000000000  picrunch_1.2.3_other_arch.tar.gz\n%s  %s\n", sum, asset)

	srv := newStaticReleaseServer(t, map[string][]byte{
		"/latest/download/checksums.txt": []byte(checksums),
		"/latest/download/" + asset:      archive,
	})

	installDir := filepath.Join(t.TempDir(), "bin")
	out, err := runShellInstaller(t, map[string]string{
		"PICRUNCH_DOWNLOAD_BASE": srv.URL,
		"PICRUNCH_INSTALL_DIR":   installDir,
		"PATH":                   os.Getenv("PATH"),
	})
	if err != nil {
		t.Fatalf("install.sh failed: %v\noutput:\n%s", err, out)
	}

	binPath := filepath.Join(installDir, "picrunch")
	info, err := os.Stat(binPath)
	if err != nil {
		t.Fatalf("expected installed binary at %s: %v", binPath, err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatalf("expected executable bit on %s, got mode %v", binPath, info.Mode())
	}
	got, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("binary content mismatch: got %q, want %q", got, payload)
	}
	if !strings.Contains(out, installDir) || !strings.Contains(out, "PATH") {
		t.Fatalf("expected PATH hint mentioning %s, got:\n%s", installDir, out)
	}
}

func TestShellInstallerPinned(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell installer test runs on Linux/macOS")
	}

	asset := fmt.Sprintf("picrunch_0.4.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	payload := []byte("#!/bin/sh\necho fake-picrunch-0.4.0\n")
	archive, sum := buildSyntheticTarGz(t, "picrunch", payload)
	checksums := fmt.Sprintf("%s  %s\n", sum, asset)

	srv := newStaticReleaseServer(t, map[string][]byte{
		"/download/v0.4.0/checksums.txt": []byte(checksums),
		"/download/v0.4.0/" + asset:      archive,
	})

	for _, version := range []string{"v0.4.0", "0.4.0"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			installDir := filepath.Join(t.TempDir(), "bin")
			out, err := runShellInstaller(t, map[string]string{
				"PICRUNCH_DOWNLOAD_BASE": srv.URL,
				"PICRUNCH_INSTALL_DIR":   installDir,
				"PICRUNCH_VERSION":       version,
				"PATH":                   installDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			})
			if err != nil {
				t.Fatalf("install.sh failed for %s: %v\noutput:\n%s", version, err, out)
			}
			got, err := os.ReadFile(filepath.Join(installDir, "picrunch"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("binary content mismatch: got %q, want %q", got, payload)
			}
			if strings.Contains(out, "PATH") {
				t.Fatalf("expected no PATH hint when install dir is in PATH, got:\n%s", out)
			}
		})
	}
}

func TestShellInstallerTamperedArchive(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell installer test runs on Linux/macOS")
	}

	asset := fmt.Sprintf("picrunch_1.2.3_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archive, sum := buildSyntheticTarGz(t, "picrunch", []byte("original"))
	tampered := append([]byte(nil), archive...)
	tampered[len(tampered)-1] ^= 0xff
	checksums := fmt.Sprintf("%s  %s\n", sum, asset)

	srv := newStaticReleaseServer(t, map[string][]byte{
		"/latest/download/checksums.txt": []byte(checksums),
		"/latest/download/" + asset:      tampered,
	})

	installDir := filepath.Join(t.TempDir(), "bin")
	out, err := runShellInstaller(t, map[string]string{
		"PICRUNCH_DOWNLOAD_BASE": srv.URL,
		"PICRUNCH_INSTALL_DIR":   installDir,
		"PATH":                   os.Getenv("PATH"),
	})
	if err == nil {
		t.Fatalf("expected non-zero exit for tampered archive, got output:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(installDir, "picrunch")); !os.IsNotExist(statErr) {
		t.Fatalf("expected binary not to be installed on checksum mismatch, statErr=%v", statErr)
	}
}

func TestShellInstallerMissingChecksum(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell installer test runs on Linux/macOS")
	}

	asset := fmt.Sprintf("picrunch_1.2.3_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archive, _ := buildSyntheticTarGz(t, "picrunch", []byte("original"))
	checksums := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  picrunch_1.2.3_other_arch.tar.gz\n"

	srv := newStaticReleaseServer(t, map[string][]byte{
		"/latest/download/checksums.txt": []byte(checksums),
		"/latest/download/" + asset:      archive,
	})

	installDir := filepath.Join(t.TempDir(), "bin")
	out, err := runShellInstaller(t, map[string]string{
		"PICRUNCH_DOWNLOAD_BASE": srv.URL,
		"PICRUNCH_INSTALL_DIR":   installDir,
		"PATH":                   os.Getenv("PATH"),
	})
	if err == nil {
		t.Fatalf("expected non-zero exit for missing checksum entry, got output:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(installDir, "picrunch")); !os.IsNotExist(statErr) {
		t.Fatalf("expected binary not to be installed when checksum is missing, statErr=%v", statErr)
	}
}

func runPowerShellInstaller(t *testing.T, overrides map[string]string) (string, error) {
	t.Helper()
	shell, err := exec.LookPath("pwsh")
	if err != nil {
		shell, err = exec.LookPath("powershell")
		if err != nil {
			t.Fatalf("neither pwsh nor powershell found on PATH: %v", err)
		}
	}
	script, err := filepath.Abs("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script)
	cmd.Env = envWithOverrides(overrides)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestPowerShellInstallerLatest(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only PowerShell installer test")
	}

	asset := fmt.Sprintf("picrunch_1.2.3_windows_%s.zip", runtime.GOARCH)
	payload := []byte("fake-picrunch-1.2.3-win")
	archive, sum := buildSyntheticZip(t, "picrunch.exe", payload)
	checksums := fmt.Sprintf("0000000000000000000000000000000000000000000000000000000000000000  picrunch_1.2.3_linux_amd64.tar.gz\n%s  %s\n", sum, asset)

	srv := newStaticReleaseServer(t, map[string][]byte{
		"/latest/download/checksums.txt": []byte(checksums),
		"/latest/download/" + asset:      archive,
	})

	installDir := filepath.Join(t.TempDir(), "picrunch")
	out, err := runPowerShellInstaller(t, map[string]string{
		"PICRUNCH_DOWNLOAD_BASE": srv.URL,
		"PICRUNCH_INSTALL_DIR":   installDir,
		"PATH":                   os.Getenv("PATH"),
	})
	if err != nil {
		t.Fatalf("install.ps1 failed: %v\noutput:\n%s", err, out)
	}

	got, err := os.ReadFile(filepath.Join(installDir, "picrunch.exe"))
	if err != nil {
		t.Fatalf("expected installed binary: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("binary content mismatch: got %q, want %q", got, payload)
	}
	if !strings.Contains(out, installDir) || !strings.Contains(out, "PATH") {
		t.Fatalf("expected PATH hint mentioning %s, got:\n%s", installDir, out)
	}
}

func TestPowerShellInstallerPinned(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only PowerShell installer test")
	}

	asset := fmt.Sprintf("picrunch_0.4.0_windows_%s.zip", runtime.GOARCH)
	payload := []byte("fake-picrunch-0.4.0-win")
	archive, sum := buildSyntheticZip(t, "picrunch.exe", payload)
	checksums := fmt.Sprintf("%s  %s\n", sum, asset)

	srv := newStaticReleaseServer(t, map[string][]byte{
		"/download/v0.4.0/checksums.txt": []byte(checksums),
		"/download/v0.4.0/" + asset:      archive,
	})

	for _, version := range []string{"v0.4.0", "0.4.0"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			installDir := filepath.Join(t.TempDir(), "picrunch")
			out, err := runPowerShellInstaller(t, map[string]string{
				"PICRUNCH_DOWNLOAD_BASE": srv.URL,
				"PICRUNCH_INSTALL_DIR":   installDir,
				"PICRUNCH_VERSION":       version,
				"PATH":                   installDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			})
			if err != nil {
				t.Fatalf("install.ps1 failed for %s: %v\noutput:\n%s", version, err, out)
			}
			got, err := os.ReadFile(filepath.Join(installDir, "picrunch.exe"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("binary content mismatch: got %q, want %q", got, payload)
			}
			if strings.Contains(out, "PATH") {
				t.Fatalf("expected no PATH hint when install dir is in PATH, got:\n%s", out)
			}
		})
	}
}

func TestPowerShellInstallerTamperedArchive(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only PowerShell installer test")
	}

	asset := fmt.Sprintf("picrunch_1.2.3_windows_%s.zip", runtime.GOARCH)
	archive, sum := buildSyntheticZip(t, "picrunch.exe", []byte("original"))
	tampered := append([]byte(nil), archive...)
	tampered[len(tampered)-1] ^= 0xff
	checksums := fmt.Sprintf("%s  %s\n", sum, asset)

	srv := newStaticReleaseServer(t, map[string][]byte{
		"/latest/download/checksums.txt": []byte(checksums),
		"/latest/download/" + asset:      tampered,
	})

	installDir := filepath.Join(t.TempDir(), "picrunch")
	out, err := runPowerShellInstaller(t, map[string]string{
		"PICRUNCH_DOWNLOAD_BASE": srv.URL,
		"PICRUNCH_INSTALL_DIR":   installDir,
		"PATH":                   os.Getenv("PATH"),
	})
	if err == nil {
		t.Fatalf("expected non-zero exit for tampered archive, got output:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(installDir, "picrunch.exe")); !os.IsNotExist(statErr) {
		t.Fatalf("expected binary not to be installed on checksum mismatch, statErr=%v", statErr)
	}
}

func TestPowerShellInstallerMissingChecksum(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only PowerShell installer test")
	}

	asset := fmt.Sprintf("picrunch_1.2.3_windows_%s.zip", runtime.GOARCH)
	archive, _ := buildSyntheticZip(t, "picrunch.exe", []byte("original"))
	checksums := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  picrunch_1.2.3_linux_amd64.tar.gz\n"

	srv := newStaticReleaseServer(t, map[string][]byte{
		"/latest/download/checksums.txt": []byte(checksums),
		"/latest/download/" + asset:      archive,
	})

	installDir := filepath.Join(t.TempDir(), "picrunch")
	out, err := runPowerShellInstaller(t, map[string]string{
		"PICRUNCH_DOWNLOAD_BASE": srv.URL,
		"PICRUNCH_INSTALL_DIR":   installDir,
		"PATH":                   os.Getenv("PATH"),
	})
	if err == nil {
		t.Fatalf("expected non-zero exit for missing checksum entry, got output:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(installDir, "picrunch.exe")); !os.IsNotExist(statErr) {
		t.Fatalf("expected binary not to be installed when checksum is missing, statErr=%v", statErr)
	}
}
