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
	state, err := json.Marshal(map[string]any{
		"status": status, "busy": busy, "installed": installed, "version": version,
	})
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
		state.offers[` + string(id) + `] = ` + string(state) + `;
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
			status = "Installed " + version
		}
		if c.isRunning(offer.ID) {
			continue
		}
		if err := c.setOfferState(ctx, offer.ID, status, false, installed, version); err != nil {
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
	if !ok || offerID == "" || (kind != "install" && kind != "uninstall") {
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
		c.runOfferAction(ctx, kind == "install", offer, application)
	}()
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

func (c *cdpConn) runOfferAction(ctx context.Context, installing bool, offer catalog.Offer, application *app) {
	installed, version, err := detectOffer(ctx, offer)
	if err != nil {
		log.Printf("detect %s before action: %v", offer.ID, err)
		_ = c.setOfferState(ctx, offer.ID, "Install detection failed: "+err.Error(), false, false, "")
		return
	}
	if installing && installed {
		_ = c.setOfferState(ctx, offer.ID, "Already installed "+version, false, true, version)
		return
	}
	if !installing && !installed {
		_ = c.setOfferState(ctx, offer.ID, "Not installed", false, false, "")
		return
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
	} else {
		err = uninstallOffer(ctx, offer, report)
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
		status = "Installed " + version
	}
	if !installing && installed {
		status = "Uninstall finished, but the app is still detected"
	}
	if setErr := c.setOfferState(ctx, offer.ID, status, false, installed, version); setErr != nil {
		log.Printf("report completed offer action: %v", setErr)
	}
	log.Printf("FrameMarket %s completed: %s", offer.ID, status)
}

func detectOffer(ctx context.Context, offer catalog.Offer) (bool, string, error) {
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
	if offer.Install.Method != "archive" {
		return fmt.Errorf("install method %q is not implemented", offer.Install.Method)
	}
	asset, ok := findOfferFile(offer.Source.Files, offer.Install.File)
	if !ok {
		return fmt.Errorf("pinned asset %q is missing from offer source", offer.Install.File)
	}
	tempDir, err := os.MkdirTemp("", "framemarket-offer-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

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
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return runOfferSteps(ctx, offer.Install.Steps, workDir, home, offer, report)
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
