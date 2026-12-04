package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

const (
	catalogURL          = "https://cryorig.github.io/FrameMarket-Catalog/catalog.json"
	catalogSignatureURL = "https://cryorig.github.io/FrameMarket-Catalog/catalog.sig"
	// Public half of the key held in the catalog repository's FRAMEMARKET_CATALOG_PRIVATE_KEY secret.
	catalogPublicKey       = "dYf+pcg4qMRrRNf3YER/DsA9yZ8NP6EmszQ41gxUE98="
	catalogRefreshInterval = time.Hour
	catalogRetryInterval   = 5 * time.Minute
	maxCatalogSize         = 16 << 20
)

// catalogStore holds the newest verified catalog. The cached copy doubles as the
// rollback floor: a fetched catalog with a lower sequence is rejected.
type catalogStore struct {
	mu           sync.RWMutex
	current      *catalog.Catalog
	generation   int
	status       string
	publicKey    ed25519.PublicKey
	cacheDir     string
	client       *http.Client
	catalogURL   string
	signatureURL string
}

func newCatalogStore(cacheDir string) (*catalogStore, error) {
	key, err := base64.StdEncoding.Strict().DecodeString(catalogPublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid built-in catalog public key")
	}
	return &catalogStore{
		publicKey:    ed25519.PublicKey(key),
		cacheDir:     cacheDir,
		client:       &http.Client{Timeout: 30 * time.Second},
		catalogURL:   catalogURL,
		signatureURL: catalogSignatureURL,
		status:       "Loading catalog…",
	}, nil
}

func defaultStateDir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "framemarket"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "framemarket"), nil
}

// Snapshot returns the current catalog (if any), a counter that changes on every update, and a status line.
func (s *catalogStore) Snapshot() (*catalog.Catalog, int, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current, s.generation, s.status
}

func (s *catalogStore) Offer(id string) (catalog.Offer, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current == nil {
		return catalog.Offer{}, false
	}
	for _, offer := range s.current.Offers {
		if offer.ID == id {
			return offer, true
		}
	}
	return catalog.Offer{}, false
}

func (s *catalogStore) LoadCache() error {
	data, err := os.ReadFile(filepath.Join(s.cacheDir, "catalog.json"))
	if err != nil {
		return err
	}
	signature, err := os.ReadFile(filepath.Join(s.cacheDir, "catalog.sig"))
	if err != nil {
		return err
	}
	result, err := catalog.VerifyAndParseCatalog(data, strings.TrimSpace(string(signature)), s.publicKey)
	if err != nil {
		return fmt.Errorf("cached catalog: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = &result
	s.generation++
	s.status = fmt.Sprintf("Catalog %d", result.Sequence)
	return nil
}

// Refresh downloads, verifies and caches the published catalog. It reports whether the catalog changed.
func (s *catalogStore) Refresh(ctx context.Context) (bool, error) {
	changed, err := s.refresh(ctx)
	if err != nil {
		s.mu.Lock()
		if s.current == nil {
			s.status = "Catalog unavailable: " + err.Error()
			s.generation++
		}
		s.mu.Unlock()
	}
	return changed, err
}

func (s *catalogStore) refresh(ctx context.Context) (bool, error) {
	data, err := s.download(ctx, s.catalogURL)
	if err != nil {
		return false, err
	}
	signature, err := s.download(ctx, s.signatureURL)
	if err != nil {
		return false, err
	}
	return s.accept(data, strings.TrimSpace(string(signature)))
}

func (s *catalogStore) accept(data []byte, signature string) (bool, error) {
	result, err := catalog.VerifyAndParseCatalog(data, signature, s.publicKey)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil {
		if result.Sequence < s.current.Sequence {
			return false, fmt.Errorf("rejected catalog sequence %d older than accepted %d", result.Sequence, s.current.Sequence)
		}
		if result.Sequence == s.current.Sequence {
			return false, nil
		}
	}
	if err := writeCatalogCache(s.cacheDir, data, signature); err != nil {
		return false, fmt.Errorf("cache catalog: %w", err)
	}
	s.current = &result
	s.generation++
	s.status = fmt.Sprintf("Catalog %d", result.Sequence)
	return true, nil
}

func (s *catalogStore) download(ctx context.Context, source string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	response, err := s.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", source, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxCatalogSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCatalogSize {
		return nil, fmt.Errorf("%s exceeds %d bytes", source, maxCatalogSize)
	}
	return data, nil
}

// writeCatalogCache replaces both files via renames. A crash between them leaves a
// pair that fails verification, which LoadCache rejects; the next refresh repairs it.
func writeCatalogCache(dir string, data []byte, signature string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "catalog.sig"), []byte(signature+"\n")); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, "catalog.json"), data)
}

func writeFileAtomic(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

func (s *catalogStore) RefreshLoop(ctx context.Context, logf func(string, ...any)) {
	for {
		wait := catalogRefreshInterval
		changed, err := s.Refresh(ctx)
		switch {
		case errors.Is(err, context.Canceled):
			return
		case err != nil:
			logf("catalog refresh failed: %v", err)
			wait = catalogRetryInterval
		case changed:
			current, _, _ := s.Snapshot()
			logf("accepted catalog sequence %d with %d offers", current.Sequence, len(current.Offers))
		}
		if !sleep(ctx, wait) {
			return
		}
	}
}

func readSteamOSVersion(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if ok && key == "VERSION_ID" {
			return strings.Trim(value, `"'`)
		}
	}
	return ""
}

// pageOffer is what the injected UI receives per offer.
type pageOffer struct {
	catalog.Offer
	Badge     catalog.Badge             `json:"badge"`
	Conflicts []catalog.Incompatibility `json:"conflicts,omitempty"`
}

type pageCatalog struct {
	Status   string      `json:"status"`
	Sequence int64       `json:"sequence"`
	Offers   []pageOffer `json:"offers"`
}

func buildPageCatalog(current *catalog.Catalog, status, steamOS string) pageCatalog {
	page := pageCatalog{Status: status, Offers: []pageOffer{}}
	if current == nil {
		return page
	}
	page.Sequence = current.Sequence
	for _, offer := range current.Offers {
		page.Offers = append(page.Offers, pageOffer{
			Offer:     offer,
			Badge:     catalog.CompatibilityBadge(offer, current.Compatibility[offer.ID], steamOS),
			Conflicts: current.Conflicts(offer.ID),
		})
	}
	return page
}
