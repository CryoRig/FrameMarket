package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

const maxExtractedSize = int64(1 << 30)

func (c *cdpConn) takeOfferAction(ctx context.Context) (string, error) {
	value, err := c.evaluate(ctx, `(() => {
		const state = window.__FrameMarketPrototype;
		if (!state || !state.action) return '';
		const action = state.action;
		state.action = '';
		return action;
	})()`, true)
	if err != nil {
		return "", err
	}
	var action string
	if err := json.Unmarshal(value.Value, &action); err != nil {
		return "", fmt.Errorf("decode offer action: %w", err)
	}
	return action, nil
}

func (c *cdpConn) setOfferState(ctx context.Context, offerID, status string, busy, installed bool, version string) error {
	return c.writeOfferState(ctx, offerID, map[string]any{
		"status": status, "busy": busy, "installed": installed, "version": version,
		"detectionError": false,
	}, false)
}

func (c *cdpConn) writeOfferState(ctx context.Context, offerID string, state map[string]any, detectionOnly bool) error {
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	id, err := json.Marshal(offerID)
	if err != nil {
		return err
	}
	expression := `(() => {
		const state = window.__FrameMarketPrototype;
		if (!state) return false;
		const previous = state.offers[` + string(id) + `];
		const next = ` + string(payload) + `;
		if (` + fmt.Sprint(detectionOnly) + ` && previous) {
			if (previous.busy) return true;
			if (previous.installed === next.installed && previous.version === next.version
				&& !!previous.detectionError === next.detectionError
				&& (!next.detectionError || previous.status === next.status)) return true;
		}
		state.offers[` + string(id) + `] = { ...previous, ...next };
		if (typeof state.refresh === 'function') state.refresh();
		return true;
	})()`
	value, err := c.evaluate(ctx, expression, true)
	if err != nil {
		return err
	}
	var updated bool
	if err := json.Unmarshal(value.Value, &updated); err != nil {
		return err
	}
	if !updated {
		return errors.New("FrameMarket page state is no longer available")
	}
	return nil
}

func (c *cdpConn) setOfferScript(ctx context.Context, offerID, script string) error {
	state, err := json.Marshal(script)
	if err != nil {
		return err
	}
	id, err := json.Marshal(offerID)
	if err != nil {
		return err
	}
	value, err := c.evaluate(ctx, `(() => {
		const state = window.__FrameMarketPrototype;
		if (!state) return false;
		const previous = state.offers[`+string(id)+`] || {};
		state.offers[`+string(id)+`] = { ...previous, script: `+string(state)+`,
			busy: false, status: 'Pinned install script verified' };
		if (typeof state.refresh === 'function') state.refresh();
		return true;
	})()`, true)
	if err != nil {
		return err
	}
	var updated bool
	if err := json.Unmarshal(value.Value, &updated); err != nil {
		return err
	}
	if !updated {
		return errors.New("FrameMarket offer state is no longer available")
	}
	return nil
}

// pushCatalog sends the current catalog to the page and refreshes install detection
// for every offer that is not in the middle of an action.
func (c *cdpConn) pushCatalog(ctx context.Context, application *app) error {
	current, _, status := application.store.Snapshot()
	page, err := json.Marshal(buildPageCatalog(current, status, application.steamOS))
	if err != nil {
		return err
	}
	value, err := c.evaluate(ctx, `(() => {
		const state = window.__FrameMarketPrototype;
		if (!state) return false;
		state.catalog = `+string(page)+`;
		if (typeof state.refresh === 'function') state.refresh();
		return true;
	})()`, true)
	if err != nil {
		return err
	}
	var updated bool
	if err := json.Unmarshal(value.Value, &updated); err != nil {
		return err
	}
	if !updated {
		return errors.New("FrameMarket page state is no longer available")
	}
	return c.refreshOfferStates(ctx, current, false)
}

func (c *cdpConn) refreshOfferStates(ctx context.Context, current *catalog.Catalog, onlyChanges bool) error {
	if current == nil {
		return nil
	}
	for _, offer := range current.Offers {
		if c.isRunning(offer.ID) {
			continue
		}
		installed, version, detectErr := detectOffer(ctx, offer)
		status := "Not installed"
		if detectErr != nil {
			status = "Install detection failed: " + detectErr.Error()
			log.Printf("detect %s: %v", offer.ID, detectErr)
		} else if installed {
			status = offerInstalledStatus(offer, version)
		}
		if c.isRunning(offer.ID) {
			continue
		}
		if err := c.writeOfferState(ctx, offer.ID, map[string]any{
			"status": status, "busy": false, "installed": installed, "version": version,
			"detectionError": detectErr != nil,
		}, onlyChanges); err != nil {
			return err
		}
	}
	return nil
}

func (c *cdpConn) isRunning(offerID string) bool {
	c.runningMu.Lock()
	defer c.runningMu.Unlock()
	return c.runningOffer == offerID
}

func (c *cdpConn) setRunning(offerID string) {
	c.runningMu.Lock()
	c.runningOffer = offerID
	c.runningMu.Unlock()
}

func parseOfferAction(action string) (kind, offerID string, ok bool) {
	kind, offerID, ok = strings.Cut(action, ":")
	if !ok || offerID == "" ||
		(kind != "install" && kind != "update" && kind != "uninstall" && kind != "show-script") {
		return "", "", false
	}
	return kind, offerID, true
}

func (c *cdpConn) startOfferAction(ctx context.Context, action string, application *app) {
	kind, offerID, ok := parseOfferAction(action)
	if !ok {
		log.Printf("unknown FrameMarket action %q", action)
		return
	}
	offer, found := application.store.Offer(offerID)
	if !found {
		_ = c.setOfferState(ctx, offerID, "This offer is no longer in the catalog", false, false, "")
		return
	}
	if !c.actionMu.TryLock() {
		installed, version, _ := detectOffer(ctx, offer)
		_ = c.setOfferState(ctx, offerID, "Another action is still running", false, installed, version)
		return
	}
	c.setRunning(offerID)
	go func() {
		defer c.actionMu.Unlock()
		defer c.setRunning("")
		switch kind {
		case "show-script":
			c.showOfferScript(ctx, offer)
		case "install", "update", "uninstall":
			c.runOfferAction(ctx, kind, offer, application)
		}
	}()
}

func (c *cdpConn) showOfferScript(ctx context.Context, offer catalog.Offer) {
	fail := func(status string) {
		installed, version, err := detectOffer(ctx, offer)
		if err != nil {
			status += "; detection failed: " + err.Error()
		}
		_ = c.setOfferState(ctx, offer.ID, status, false, installed, version)
	}
	if offer.Install.Method != "script" {
		log.Printf("offer %s has no install script to show", offer.ID)
		return
	}
	asset, ok := findOfferFile(offer.Source.Files, offer.Install.File)
	if !ok {
		fail("Pinned install script is missing from offer source")
		return
	}
	if asset.Size > maxScriptPreviewSize {
		fail("Install script is too large to preview safely")
		return
	}
	tempDir, err := os.MkdirTemp("", "framemarket-script-")
	if err != nil {
		log.Printf("create script preview directory: %v", err)
		fail("Could not load install script: " + err.Error())
		return
	}
	defer os.RemoveAll(tempDir)
	scriptPath := filepath.Join(tempDir, asset.Name)
	if err := downloadPinnedFile(ctx, asset, scriptPath); err != nil {
		log.Printf("verify script preview for %s: %v", offer.ID, err)
		fail("Could not verify install script: " + err.Error())
		return
	}
	script, err := os.ReadFile(scriptPath)
	if err != nil {
		log.Printf("read script preview for %s: %v", offer.ID, err)
		fail("Could not read install script: " + err.Error())
		return
	}
	if !utf8.Valid(script) {
		fail("Install script is not valid UTF-8 text")
		return
	}
	if err := c.setOfferScript(ctx, offer.ID, string(script)); err != nil {
		log.Printf("show script preview for %s: %v", offer.ID, err)
	}
}

// installBlocked repeats the UI's checks so a stale page cannot bypass them.
func installBlocked(ctx context.Context, offer catalog.Offer, application *app) string {
	current, _, _ := application.store.Snapshot()
	if current == nil {
		return "Catalog is not loaded"
	}
	badge := catalog.CompatibilityBadge(offer, current.Compatibility[offer.ID], application.steamOS)
	if badge.Blocked {
		return badge.Label
	}
	for _, conflict := range current.Conflicts(offer.ID) {
		other, found := application.store.Offer(conflict.ID)
		if !found {
			continue
		}
		if installed, _, err := detectOffer(ctx, other); err == nil && installed {
			return "Conflicts with installed " + other.Name
		}
	}
	return ""
}

func (c *cdpConn) runOfferAction(ctx context.Context, kind string, offer catalog.Offer, application *app) {
	installing := kind == "install"
	uninstalling := kind == "uninstall"
	installed, version, err := detectOffer(ctx, offer)
	if err != nil {
		log.Printf("detect %s before action: %v", offer.ID, err)
		_ = c.setOfferState(ctx, offer.ID, "Install detection failed: "+err.Error(), false, false, "")
		return
	}
	if installing && installed {
		_ = c.setOfferState(ctx, offer.ID, offerInstalledStatus(offer, version), false, true, version)
		return
	}
	if !installing && !installed {
		_ = c.setOfferState(ctx, offer.ID, "Not installed", false, false, "")
		return
	}
	if kind == "update" && offer.Install.Method == "flatpak" && version == offer.Install.Commit {
		_ = c.setOfferState(ctx, offer.ID, "Already at the pinned Flatpak commit", false, true, version)
		return
	}
	if kind == "update" && offer.Install.Method == "flatpak" {
		current, _, _ := application.store.Snapshot()
		if current == nil {
			_ = c.setOfferState(ctx, offer.ID, "Update unavailable: catalog is not loaded", false, true, version)
			return
		}
		badge := catalog.CompatibilityBadge(offer, current.Compatibility[offer.ID], application.steamOS)
		if badge.Blocked {
			_ = c.setOfferState(ctx, offer.ID, "Update unavailable: "+badge.Label, false, true, version)
			return
		}
	}
	if installing {
		if reason := installBlocked(ctx, offer, application); reason != "" {
			_ = c.setOfferState(ctx, offer.ID, "Not installed: "+reason, false, false, "")
			return
		}
	}

	report := func(status string) {
		if setErr := c.setOfferState(ctx, offer.ID, status, true, !installing, version); setErr != nil {
			log.Printf("update offer status: %v", setErr)
		}
	}
	if installing {
		err = installOffer(ctx, offer, report)
	} else if uninstalling {
		err = uninstallOffer(ctx, offer, report)
	} else {
		err = updateOffer(ctx, offer, report)
	}
	if err != nil {
		log.Printf("FrameMarket %s failed: %v", offer.ID, err)
		installed, version, detectErr := detectOffer(ctx, offer)
		status := "Action failed: " + err.Error()
		if detectErr != nil {
			status += "; detection failed: " + detectErr.Error()
		}
		if setErr := c.setOfferState(ctx, offer.ID, status, false, installed, version); setErr != nil {
			log.Printf("report failed offer action: %v", setErr)
		}
		return
	}

	installed, version, err = detectOffer(ctx, offer)
	if err != nil {
		log.Printf("detect %s after action: %v", offer.ID, err)
		if setErr := c.setOfferState(ctx, offer.ID, "Action finished, but install detection failed: "+err.Error(), false, false, ""); setErr != nil {
			log.Printf("report offer detection failure: %v", setErr)
		}
		return
	}
	status := "Not installed"
	if installed {
		status = offerInstalledStatus(offer, version)
	} else if installing {
		status = "Install completed, but this offer is not detected"
		if offer.Install.Method == "wizard" {
			status = "Setup completed, but this offer is not detected"
		}
	}
	if uninstalling && installed {
		status = "Uninstall finished, but the app is still detected"
	}
	if setErr := c.setOfferState(ctx, offer.ID, status, false, installed, version); setErr != nil {
		log.Printf("report completed offer action: %v", setErr)
	}
	log.Printf("FrameMarket %s completed: %s", offer.ID, status)
}

func offerInstalledStatus(offer catalog.Offer, version string) string {
	if offer.Install.Method == "flatpak" && len(version) >= 12 {
		return "Installed Flatpak commit " + version[:12]
	}
	if version == "" {
		return "Installed"
	}
	return "Installed " + version
}

func detectOffer(ctx context.Context, offer catalog.Offer) (bool, string, error) {
	if offer.Detect.Type == "flatpak" {
		list, err := runFlatpakCommand(ctx, "list", "--user", "--app", "--columns=application,branch")
		if err != nil {
			return false, "", fmt.Errorf("list user Flatpaks: %w: %s", err, strings.TrimSpace(string(list)))
		}
		branch, found, err := findFlatpakBranch(string(list), offer.Install.App, flatpakBranch(offer))
		if err != nil {
			return false, "", err
		}
		if !found {
			return false, "", nil
		}
		ref := offer.Install.App
		if branch != "" {
			ref += "//" + branch
		}
		output, err := runFlatpakCommand(ctx, "info", "--user", "--show-commit", ref)
		if err != nil {
			return false, "", fmt.Errorf("query Flatpak installation: %w: %s", err, strings.TrimSpace(string(output)))
		}
		commit := strings.TrimSpace(string(output))
		if commit == "" {
			return false, "", errors.New("Flatpak returned an empty installed commit")
		}
		return true, commit, nil
	}
	if offer.Detect.Type != "file" && offer.Detect.Type != "command" {
		return false, "", fmt.Errorf("detection type %q is not implemented", offer.Detect.Type)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false, "", err
	}
	if offer.Detect.Type == "file" {
		detectPath, err := expandOfferValue(offer.Detect.Path, home, "", offer)
		if err != nil {
			return false, "", err
		}
		info, err := os.Lstat(detectPath)
		if errors.Is(err, os.ErrNotExist) {
			return false, "", nil
		}
		if err != nil {
			return false, "", err
		}
		if !info.Mode().IsRegular() {
			return false, "", fmt.Errorf("%s is not a regular file", detectPath)
		}
	} else {
		if _, err := runOfferCommand(ctx, offer.Detect.Run, "", home, "", offer); err != nil {
			return false, "", fmt.Errorf("run command detector: %w", err)
		}
	}
	if offer.Detect.Version == nil {
		return true, "", nil
	}
	output, err := runOfferCommand(ctx, offer.Detect.Version.Run, "", home, "", offer)
	if err != nil {
		return false, "", fmt.Errorf("run version detector: %w: %s", err, strings.TrimSpace(string(output)))
	}
	matches := regexp.MustCompile(offer.Detect.Version.Match).FindStringSubmatch(string(output))
	if len(matches) == 0 {
		return false, "", fmt.Errorf("version detector output did not match %q", offer.Detect.Version.Match)
	}
	version := strings.TrimSpace(matches[0])
	if len(matches) > 1 {
		version = strings.TrimSpace(matches[1])
	}
	if version == "" {
		return false, "", errors.New("version detector returned an empty version")
	}
	return true, version, nil
}

func installOffer(ctx context.Context, offer catalog.Offer, report func(string)) error {
	if offer.Install.Method == "flatpak" {
		return installFlatpak(ctx, offer, report)
	}
	asset, ok := findOfferFile(offer.Source.Files, offer.Install.File)
	if offer.Install.Method != "wizard" && !ok {
		return fmt.Errorf("pinned asset %q is missing from offer source", offer.Install.File)
	}
	if offer.Install.Method == "wizard" && offer.Install.File != "" && !ok {
		return fmt.Errorf("pinned wizard asset %q is missing from offer source", offer.Install.File)
	}
	tempDir, err := os.MkdirTemp("", "framemarket-offer-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	switch offer.Install.Method {
	case "appimage":
		report("Downloading pinned AppImage " + offer.Version + "…")
		downloadPath := filepath.Join(tempDir, filepath.Base(asset.Name))
		if err := downloadPinnedFile(ctx, asset, downloadPath); err != nil {
			return err
		}
		report("Verifying and placing AppImage…")
		if err := placeAppImage(downloadPath, offer.Install.Target, home, offer); err != nil {
			return err
		}
		return runOfferSteps(ctx, offer.Install.Steps, "", home, offer, report)
	case "archive":
		archivePath := filepath.Join(tempDir, filepath.Base(asset.Name))
		report("Downloading pinned release " + offer.Version + "…")
		if err := downloadPinnedFile(ctx, asset, archivePath); err != nil {
			return err
		}
		if !strings.HasSuffix(strings.ToLower(asset.Name), ".tar.gz") &&
			!strings.HasSuffix(strings.ToLower(asset.Name), ".tgz") {
			return fmt.Errorf("archive format for %q is not supported", asset.Name)
		}
		report("Verifying checksum and extracting release…")
		workDir := filepath.Join(tempDir, "work")
		if err := os.Mkdir(workDir, 0o700); err != nil {
			return err
		}
		if err := extractPinnedArchive(archivePath, workDir, offer.Install.StripComponents); err != nil {
			return err
		}
		if len(offer.Install.Steps) == 0 {
			return errors.New("archive offer has no install steps")
		}
		return runOfferSteps(ctx, offer.Install.Steps, workDir, home, offer, report)
	case "script":
		report("Downloading pinned install script " + offer.Version + "…")
		workDir := filepath.Join(tempDir, "work")
		if err := os.Mkdir(workDir, 0o700); err != nil {
			return err
		}
		scriptPath := filepath.Join(workDir, filepath.Base(asset.Name))
		if err := downloadPinnedFile(ctx, asset, scriptPath); err != nil {
			return err
		}
		if err := os.Chmod(scriptPath, 0o700); err != nil {
			return err
		}
		report("Running reviewed install steps…")
		return runOfferSteps(ctx, offer.Install.Steps, workDir, home, offer, report)
	case "wizard":
		workDir := filepath.Join(tempDir, "work")
		if err := os.Mkdir(workDir, 0o700); err != nil {
			return err
		}
		if offer.Install.File != "" {
			report("Downloading pinned setup wizard " + offer.Version + "…")
			wizardPath := filepath.Join(workDir, filepath.Base(asset.Name))
			if err := downloadPinnedFile(ctx, asset, wizardPath); err != nil {
				return err
			}
			if err := os.Chmod(wizardPath, 0o700); err != nil {
				return err
			}
		}
		if len(offer.Install.Steps) > 0 {
			report("Preparing setup wizard…")
			if err := runOfferSteps(ctx, offer.Install.Steps, workDir, home, offer, report); err != nil {
				return err
			}
		}
		report("Starting the setup wizard…")
		output, err := runOfferCommand(ctx, offer.Install.Run, "", home, workDir, offer)
		if fallback := appImageFallbackCommand(offer.Install.Run, output, asset.Name, home, workDir, offer); len(fallback) > 0 {
			report("AppImage could not mount; retrying with its extraction mode…")
			output, err = runOfferCommand(ctx, fallback, "", home, workDir, offer)
		}
		if err != nil {
			return fmt.Errorf("setup wizard failed: %w: %s", err, strings.TrimSpace(string(output)))
		}
		return nil
	default:
		return fmt.Errorf("install method %q is not implemented", offer.Install.Method)
	}
}

const maxScriptPreviewSize = int64(1 << 20)

func appImageFallbackCommand(command []string, output []byte, assetName, home, workDir string, offer catalog.Offer) []string {
	if len(command) == 0 || !strings.EqualFold(filepath.Ext(assetName), ".AppImage") {
		return nil
	}
	if !strings.Contains(strings.ToLower(string(output)), "fuse") {
		return nil
	}
	executable, err := expandOfferValue(command[0], home, workDir, offer)
	if err != nil {
		return nil
	}
	expected := filepath.Join(workDir, filepath.Base(assetName))
	if !filepath.IsAbs(executable) || !sameFilePath(executable, expected) {
		return nil
	}
	for _, arg := range command[1:] {
		if arg == "--appimage-extract-and-run" {
			return nil
		}
	}
	fallback := append([]string(nil), command...)
	return append(fallback, "--appimage-extract-and-run")
}

func sameFilePath(left, right string) bool {
	return filepath.Clean(left) == filepath.Clean(right)
}

func placeAppImage(source, target, home string, offer catalog.Offer) error {
	expandedTarget, err := expandOfferValue(target, home, "", offer)
	if err != nil {
		return err
	}
	homeAbs, err := filepath.Abs(home)
	if err != nil {
		return err
	}
	targetAbs, err := filepath.Abs(expandedTarget)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(homeAbs, targetAbs)
	if err != nil || relative == "." || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return errors.New("AppImage target must be inside the user's home directory")
	}
	if !filepath.IsLocal(relative) {
		return errors.New("AppImage target must be a local path")
	}
	homeReal, err := filepath.EvalSymlinks(homeAbs)
	if err != nil {
		return err
	}
	parentRelative, err := filepath.Rel(homeAbs, filepath.Dir(targetAbs))
	if err != nil {
		return err
	}
	parentReal, err := ensureAppImageParent(homeReal, parentRelative)
	if err != nil {
		return err
	}
	targetPath := filepath.Join(parentReal, filepath.Base(targetAbs))
	if info, err := os.Lstat(targetPath); err == nil && info.IsDir() {
		return errors.New("AppImage target is a directory")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temporary, err := os.CreateTemp(parentReal, ".framemarket-appimage-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	input, err := os.Open(source)
	if err != nil {
		_ = temporary.Close()
		return err
	}
	_, copyErr := io.Copy(temporary, input)
	inputErr := input.Close()
	if copyErr != nil {
		_ = temporary.Close()
		return copyErr
	}
	if inputErr != nil {
		_ = temporary.Close()
		return inputErr
	}
	if err := temporary.Chmod(0o755); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, targetPath); err != nil {
		return err
	}
	return nil
}

func ensureAppImageParent(home, relative string) (string, error) {
	current := home
	if relative == "." {
		return current, nil
	}
	for _, component := range strings.Split(relative, string(filepath.Separator)) {
		if component == "" || component == "." || component == ".." {
			return "", errors.New("AppImage parent path is not inside the user's home directory")
		}
		next := filepath.Join(current, component)
		info, err := os.Lstat(next)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(next, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			info, err = os.Lstat(next)
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			next, err = filepath.EvalSymlinks(next)
			if err != nil {
				return "", err
			}
			resolvedRelative, err := filepath.Rel(home, next)
			if err != nil || resolvedRelative == ".." ||
				strings.HasPrefix(resolvedRelative, ".."+string(filepath.Separator)) {
				return "", errors.New("AppImage target resolves outside the user's home directory")
			}
			info, err = os.Stat(next)
			if err != nil {
				return "", err
			}
		}
		if !info.IsDir() {
			return "", fmt.Errorf("AppImage parent %s is not a directory", next)
		}
		current = next
	}
	return current, nil
}

func downloadPinnedFile(ctx context.Context, asset catalog.SourceFile, destination string) error {
	client := &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if request.URL.Scheme != "https" {
				return errors.New("refusing non-HTTPS redirect for offer asset")
			}
			if len(via) >= 10 {
				return errors.New("too many redirects downloading offer asset")
			}
			return nil
		},
	}
	return downloadPinnedFileWithClient(ctx, asset, destination, client)
}

func downloadPinnedFileWithClient(ctx context.Context, asset catalog.SourceFile, destination string, client *http.Client) error {
	if !strings.HasPrefix(asset.URL, "https://") {
		return errors.New("refusing non-HTTPS offer asset URL")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("download offer asset: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download offer asset: HTTP %s", response.Status)
	}
	if response.ContentLength >= 0 && response.ContentLength != asset.Size {
		return fmt.Errorf("offer asset size is %d bytes, expected %d", response.ContentLength, asset.Size)
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, asset.Size+1))
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if size != asset.Size {
		return fmt.Errorf("downloaded %d bytes, expected %d", size, asset.Size)
	}
	if actual := hex.EncodeToString(hash.Sum(nil)); actual != asset.SHA256 {
		return fmt.Errorf("release checksum mismatch: got %s", actual)
	}
	return nil
}

func extractPinnedArchive(archivePath, destination string, stripComponents int) error {
	if stripComponents < 0 {
		return errors.New("strip_components must not be negative")
	}
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer compressed.Close()

	reader := tar.NewReader(compressed)
	var extracted int64
	rootSeen := false
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read offer archive: %w", err)
		}
		if strings.Contains(header.Name, `\`) || path.IsAbs(header.Name) {
			return fmt.Errorf("unsafe archive path %q", header.Name)
		}
		name := path.Clean(header.Name)
		if name == "." || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("unsafe archive path %q", header.Name)
		}
		parts := strings.Split(name, "/")
		if stripComponents >= len(parts) {
			if header.Typeflag == tar.TypeDir {
				rootSeen = true
				continue
			}
			return fmt.Errorf("archive path %q is shorter than strip_components", header.Name)
		}
		relative := filepath.FromSlash(strings.Join(parts[stripComponents:], "/"))
		if !filepath.IsLocal(relative) {
			return fmt.Errorf("unsafe archive path %q", header.Name)
		}
		rootSeen = true
		target := filepath.Join(destination, relative)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if header.Size < 0 || extracted > maxExtractedSize-header.Size {
				return errors.New("release archive exceeds extraction limit")
			}
			extracted += header.Size
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(header.Mode) & 0o755
			if mode&0o444 == 0 {
				mode |= 0o400
			}
			output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.CopyN(output, reader, header.Size)
			closeErr := output.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("unsupported archive entry type %d for %q", header.Typeflag, header.Name)
		}
	}
	if !rootSeen {
		return errors.New("release archive is empty")
	}
	return nil
}

func uninstallOffer(ctx context.Context, offer catalog.Offer, report func(string)) error {
	if offer.Install.Method == "flatpak" {
		report("Removing user Flatpak…")
		output, err := runFlatpakCommand(ctx, flatpakUninstallArgs(offer)...)
		if err != nil {
			return fmt.Errorf("uninstall Flatpak: %w: %s", err, strings.TrimSpace(string(output)))
		}
		return nil
	}
	action := offer.Actions.Uninstall
	if action == nil {
		return errors.New("offer does not define an uninstall action")
	}
	if action.Manual != "" || action.Unsupported {
		return errors.New("offer does not provide an automated uninstall action")
	}
	if len(action.Steps) == 0 {
		return errors.New("offer uninstall action has no steps")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return runOfferSteps(ctx, action.Steps, "", home, offer, report)
}

func updateOffer(ctx context.Context, offer catalog.Offer, report func(string)) error {
	if offer.Install.Method == "flatpak" {
		return updateFlatpak(ctx, offer, report)
	}
	if offer.Actions.Update == nil {
		return installOffer(ctx, offer, report)
	}
	action := offer.Actions.Update
	if action.Manual != "" || action.Unsupported {
		return errors.New("offer does not provide an automated update action")
	}
	if len(action.Steps) == 0 {
		return errors.New("offer update action has no steps")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return runOfferSteps(ctx, action.Steps, "", home, offer, report)
}

func flatpakRemote(offer catalog.Offer) string {
	if offer.Install.Remote != "" {
		return offer.Install.Remote
	}
	return "flathub"
}

func flatpakRef(offer catalog.Offer) string {
	branch := flatpakBranch(offer)
	if branch != "" {
		return offer.Install.App + "//" + branch
	}
	return offer.Install.App
}

func flatpakBranch(offer catalog.Offer) string {
	if offer.Install.Branch != "" {
		return offer.Install.Branch
	}
	return offer.Source.Branch
}

func findFlatpakBranch(list, appID, requestedBranch string) (string, bool, error) {
	var found string
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != appID {
			continue
		}
		branch := ""
		if len(fields) > 1 {
			branch = fields[1]
		}
		if requestedBranch != "" && branch != requestedBranch {
			continue
		}
		if found != "" && found != branch {
			return "", false, fmt.Errorf("multiple installed branches for Flatpak %s; set install.branch", appID)
		}
		found = branch
	}
	return found, found != "", nil
}

func runFlatpakCommand(ctx context.Context, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "flatpak", args...)
	return command.CombinedOutput()
}

func flatpakInstallArgs(offer catalog.Offer) []string {
	return []string{"install", "--user", "--assumeyes", "--noninteractive",
		"--app", flatpakRemote(offer), flatpakRef(offer)}
}

func flatpakUpdateArgs(offer catalog.Offer) []string {
	return []string{"update", "--user", "--assumeyes", "--noninteractive",
		"--app", "--commit=" + offer.Install.Commit, flatpakRef(offer)}
}

func flatpakUninstallArgs(offer catalog.Offer) []string {
	return []string{"uninstall", "--user", "--assumeyes", "--noninteractive", "--app", flatpakRef(offer)}
}

func ensureFlatpakRemote(ctx context.Context, offer catalog.Offer) error {
	if offer.Source.Remote == "" {
		return nil
	}
	output, err := runFlatpakCommand(ctx, "remote-add", "--user", "--if-not-exists",
		flatpakRemote(offer), offer.Source.Remote)
	if err != nil {
		return fmt.Errorf("configure Flatpak remote: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func installFlatpak(ctx context.Context, offer catalog.Offer, report func(string)) error {
	installed, _, err := detectOffer(ctx, offer)
	if err != nil {
		return fmt.Errorf("check Flatpak before install: %w", err)
	}
	if installed {
		return errors.New("Flatpak became installed before install started; refresh and use Update")
	}
	if err := ensureFlatpakRemote(ctx, offer); err != nil {
		return err
	}
	report("Installing user Flatpak from " + flatpakRemote(offer) + "…")
	output, err := runFlatpakCommand(ctx, flatpakInstallArgs(offer)...)
	if err != nil {
		return fmt.Errorf("install Flatpak: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if err := updateFlatpak(ctx, offer, report); err != nil {
		cleanupOutput, cleanupErr := runFlatpakCommand(ctx, flatpakUninstallArgs(offer)...)
		if cleanupErr != nil {
			return errors.Join(err, fmt.Errorf("remove unpinned Flatpak after failure: %w: %s",
				cleanupErr, strings.TrimSpace(string(cleanupOutput))))
		}
		return err
	}
	return nil
}

func updateFlatpak(ctx context.Context, offer catalog.Offer, report func(string)) error {
	if err := ensureFlatpakRemote(ctx, offer); err != nil {
		return err
	}
	report("Applying pinned Flatpak commit…")
	output, err := runFlatpakCommand(ctx, flatpakUpdateArgs(offer)...)
	if err != nil {
		return fmt.Errorf("update Flatpak to pinned commit: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func runOfferSteps(ctx context.Context, steps []catalog.Step, workDir, home string, offer catalog.Offer, report func(string)) error {
	for index, step := range steps {
		if step.Admin {
			return fmt.Errorf("offer step %d requires admin privileges, which are not implemented", index+1)
		}
		status := step.Explain
		if status == "" {
			status = fmt.Sprintf("Running offer step %d…", index+1)
		}
		report(status)
		output, err := runOfferCommand(ctx, step.Run, step.CWD, home, workDir, offer)
		if err != nil {
			return fmt.Errorf("offer step %d failed: %w: %s", index+1, err, strings.TrimSpace(string(output)))
		}
		log.Printf("offer %s step %d: %s", offer.ID, index+1, strings.TrimSpace(string(output)))
	}
	return nil
}

func runOfferCommand(ctx context.Context, command []string, cwd, home, workDir string, offer catalog.Offer) ([]byte, error) {
	if len(command) == 0 {
		return nil, errors.New("offer command is empty")
	}
	args := make([]string, len(command))
	for index, arg := range command {
		expanded, err := expandOfferValue(arg, home, workDir, offer)
		if err != nil {
			return nil, err
		}
		args[index] = expanded
	}
	expandedCWD, err := expandOfferValue(cwd, home, workDir, offer)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	if expandedCWD != "" {
		cmd.Dir = expandedCWD
	}
	return cmd.CombinedOutput()
}

func expandOfferValue(value, home, workDir string, offer catalog.Offer) (string, error) {
	dataDir := filepath.Join(home, ".local", "share", "framemarket", "offers", offer.ID)
	replacer := strings.NewReplacer(
		"${HOME}", home,
		"${WORKDIR}", workDir,
		"${VERSION}", offer.Version,
		"${OFFER_DATA}", dataDir,
	)
	expanded := replacer.Replace(value)
	if strings.Contains(expanded, "${") {
		return "", fmt.Errorf("unsupported variable in offer value %q", value)
	}
	return expanded, nil
}

func findOfferFile(files []catalog.SourceFile, name string) (catalog.SourceFile, bool) {
	for _, file := range files {
		if file.Name == name {
			return file, true
		}
	}
	return catalog.SourceFile{}, false
}
