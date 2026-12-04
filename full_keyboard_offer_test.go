package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

func writeTestArchive(t *testing.T, entries []tar.Header) string {
	t.Helper()
	filename := filepath.Join(t.TempDir(), "test.tar.gz")
	file, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	compressed := gzip.NewWriter(file)
	writer := tar.NewWriter(compressed)
	for _, entry := range entries {
		if err := writer.WriteHeader(&entry); err != nil {
			t.Fatal(err)
		}
		if entry.Typeflag == tar.TypeReg {
			data := []byte("test")
			if _, err := writer.Write(data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return filename
}

func TestExtractFullKeyboardArchive(t *testing.T) {
	root := "framekeyboard-0.20.0-aarch64/"
	archive := writeTestArchive(t, []tar.Header{
		{Name: root, Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: root + "install.sh", Typeflag: tar.TypeReg, Mode: 0o755, Size: 4},
		{Name: root + "bin/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: root + "bin/framekeyboard", Typeflag: tar.TypeReg, Mode: 0o755, Size: 4},
	})
	destination := t.TempDir()
	if err := extractPinnedArchive(archive, destination, 1); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"install.sh", filepath.Join("bin", "framekeyboard")} {
		if _, err := os.Stat(filepath.Join(destination, file)); err != nil {
			t.Fatalf("expected extracted %s: %v", file, err)
		}
	}
}

func TestExtractPinnedArchivePreservesRootWhenStripComponentsIsZero(t *testing.T) {
	root := "framekeyboard-0.20.0-aarch64/"
	archive := writeTestArchive(t, []tar.Header{
		{Name: root, Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: root + "install.sh", Typeflag: tar.TypeReg, Mode: 0o755, Size: 4},
	})
	destination := t.TempDir()
	if err := extractPinnedArchive(archive, destination, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(destination, "framekeyboard-0.20.0-aarch64", "install.sh")); err != nil {
		t.Fatalf("expected archive root to be retained: %v", err)
	}
}

func TestExtractFullKeyboardArchiveRejectsTraversalAndLinks(t *testing.T) {
	root := "framekeyboard-0.20.0-aarch64/"
	for _, entry := range []tar.Header{
		{Name: root + "../../outside", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4},
		{Name: root + "link", Typeflag: tar.TypeSymlink, Linkname: "../../outside"},
	} {
		t.Run(entry.Name, func(t *testing.T) {
			archive := writeTestArchive(t, []tar.Header{entry})
			if err := extractPinnedArchive(archive, t.TempDir(), 1); err == nil {
				t.Fatal("extractPinnedArchive() accepted an unsafe entry")
			}
		})
	}
}

func TestDownloadPinnedFileVerifiesSizeAndChecksum(t *testing.T) {
	payload := []byte("pinned test asset")
	sum := sha256.Sum256(payload)
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write(payload)
	}))
	defer server.Close()
	asset := catalog.SourceFile{
		Name:   "test.tar.gz",
		URL:    server.URL,
		SHA256: hex.EncodeToString(sum[:]),
		Size:   int64(len(payload)),
	}
	destination := filepath.Join(t.TempDir(), asset.Name)
	if err := downloadPinnedFileWithClient(context.Background(), asset, destination, server.Client()); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != string(payload) {
		t.Fatalf("downloaded %q, want %q", actual, payload)
	}

	asset.Size++
	if err := downloadPinnedFileWithClient(context.Background(), asset, filepath.Join(t.TempDir(), asset.Name), server.Client()); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatal("downloadPinnedFileWithClient() accepted a size mismatch")
	}
	asset.Size--
	asset.SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	if err := downloadPinnedFileWithClient(context.Background(), asset, filepath.Join(t.TempDir(), asset.Name), server.Client()); err == nil {
		t.Fatal("downloadPinnedFileWithClient() accepted a checksum mismatch")
	}
	asset.URL = "http://example.test/asset"
	if err := downloadPinnedFileWithClient(context.Background(), asset, filepath.Join(t.TempDir(), asset.Name), server.Client()); err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Fatal("non-HTTPS asset URL was not rejected")
	}
}
