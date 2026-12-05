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
	"runtime"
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

func TestPlaceAppImageIsExecutableAndStaysInsideHome(t *testing.T) {
	home := t.TempDir()
	source := filepath.Join(t.TempDir(), "tool.AppImage")
	if err := os.WriteFile(source, []byte("AppImage payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	offer := catalog.Offer{ID: "io.github.example.tool", Version: "1.0.0"}
	target := filepath.Join(home, "Applications", "Tool.AppImage")
	targetValue := filepath.ToSlash(strings.Replace(target, home, "${HOME}", 1))
	if err := placeAppImage(source, targetValue, home, offer); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(installed) != "AppImage payload" {
		t.Fatalf("installed payload = %q", installed)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("AppImage is not executable: mode %v", info.Mode().Perm())
	}

	if err := placeAppImage(source, "${HOME}/../outside.AppImage", home, offer); err == nil ||
		!strings.Contains(err.Error(), "inside") {
		t.Fatalf("AppImage target outside HOME was accepted: %v", err)
	}
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(home, "Applications")); err != nil {
			t.Fatal(err)
		}
		if err := placeAppImage(source, "${HOME}/Applications/Tool.AppImage", home, offer); err == nil ||
			!strings.Contains(err.Error(), "outside") {
			t.Fatalf("AppImage target through an escaping symlink was accepted: %v", err)
		}
		if _, err := os.Stat(filepath.Join(outside, "Tool.AppImage")); !os.IsNotExist(err) {
			t.Fatalf("AppImage was written outside HOME: err=%v", err)
		}
	}
}

func TestFlatpakCommandsAreUserScopedAndPinned(t *testing.T) {
	offer := catalog.Offer{
		Install: catalog.Install{
			Method: "flatpak", App: "org.example.Tool", Remote: "flathub",
			Commit: strings.Repeat("a", 64),
		},
		Source: catalog.Source{Branch: "stable"},
	}
	if got := flatpakRef(offer); got != "org.example.Tool//stable" {
		t.Fatalf("flatpakRef() = %q", got)
	}
	if got := flatpakRemote(offer); got != "flathub" {
		t.Fatalf("flatpakRemote() = %q", got)
	}
	installArgs := strings.Join(flatpakInstallArgs(offer), " ")
	for _, expected := range []string{"install", "--user", "--app", "flathub", "org.example.Tool//stable"} {
		if !strings.Contains(installArgs, expected) {
			t.Errorf("Flatpak install args %q missing %q", installArgs, expected)
		}
	}
	updateArgs := strings.Join(flatpakUpdateArgs(offer), " ")
	for _, expected := range []string{"update", "--user", "--app", "--commit=" + offer.Install.Commit, "org.example.Tool//stable"} {
		if !strings.Contains(updateArgs, expected) {
			t.Errorf("Flatpak update args %q missing %q", updateArgs, expected)
		}
	}
	uninstallArgs := strings.Join(flatpakUninstallArgs(offer), " ")
	if !strings.Contains(uninstallArgs, "uninstall --user") {
		t.Errorf("Flatpak uninstall args are not user-scoped: %q", uninstallArgs)
	}
}

func TestFindFlatpakBranch(t *testing.T) {
	list := "Application ID\tBranch\norg.example.Other\tstable\norg.example.Tool\tbeta\n"
	if branch, found, err := findFlatpakBranch(list, "org.example.Tool", "beta"); err != nil || !found || branch != "beta" {
		t.Fatalf("findFlatpakBranch() = %q, %v, %v", branch, found, err)
	}
	if _, found, err := findFlatpakBranch(list, "org.example.Tool", "stable"); err != nil || found {
		t.Fatalf("branch mismatch matched: found=%v err=%v", found, err)
	}
	list += "org.example.Tool\tstable\n"
	if _, _, err := findFlatpakBranch(list, "org.example.Tool", ""); err == nil {
		t.Fatal("multiple Flatpak branches were silently selected")
	}
}

func TestAppImageFallbackRequiresFUSEFailureAndPinnedExecutable(t *testing.T) {
	home, workDir := t.TempDir(), t.TempDir()
	offer := catalog.Offer{ID: "io.github.example.wizard", Version: "1.0.0"}
	command := []string{"${WORKDIR}/installer.AppImage"}
	output := []byte("AppImages require FUSE to run.")
	fallback := appImageFallbackCommand(command, output, "installer.AppImage", home, workDir, offer)
	if len(fallback) != 2 || fallback[1] != "--appimage-extract-and-run" {
		t.Fatalf("AppImage fallback command = %v", fallback)
	}
	if got := appImageFallbackCommand(command, []byte("wizard failed"), "installer.AppImage", home, workDir, offer); len(got) != 0 {
		t.Fatalf("non-FUSE failure retried: %v", got)
	}
	if got := appImageFallbackCommand([]string{"/tmp/unpinned.AppImage"}, output, "installer.AppImage", home, workDir, offer); len(got) != 0 {
		t.Fatalf("unrelated AppImage command retried: %v", got)
	}
	if got := appImageFallbackCommand(command, output, "installer.tar.gz", home, workDir, offer); len(got) != 0 {
		t.Fatalf("non-AppImage asset retried: %v", got)
	}
}

func TestWizardCommandHelperProcess(t *testing.T) {
	outputPath := os.Getenv("FM_WIZARD_TEST_OUTPUT")
	if outputPath == "" {
		return
	}
	if err := os.WriteFile(outputPath, []byte("wizard ran"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWizardCommandRunsInPreparedWorkdir(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	outputPath := filepath.Join(t.TempDir(), "wizard-output")
	t.Setenv("FM_WIZARD_TEST_OUTPUT", outputPath)
	offer := catalog.Offer{ID: "io.github.example.wizard", Version: "1.0.0"}
	output, err := runOfferCommand(context.Background(),
		[]string{executable, "-test.run=^TestWizardCommandHelperProcess$"},
		"${WORKDIR}", t.TempDir(), workDir, offer)
	if err != nil {
		t.Fatalf("run setup wizard: %v: %s", err, output)
	}
	result, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(result) != "wizard ran" {
		t.Fatalf("wizard result = %q", result)
	}
}
