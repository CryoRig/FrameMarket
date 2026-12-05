package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

type signedCatalog struct {
	data      []byte
	signature string
}

func signedTestCatalog(t *testing.T, privateKey ed25519.PrivateKey, sequence int64) signedCatalog {
	t.Helper()
	catalogData, err := catalog.LoadOffers(filepath.Join("testdata", "catalog", "offers"))
	if err != nil {
		t.Fatal(err)
	}
	catalogData.Sequence = sequence
	data, err := catalog.MarshalCatalog(catalogData)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := catalog.SignCatalog(data, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return signedCatalog{data: data, signature: signature}
}

func newTestStore(t *testing.T, published *signedCatalog) (*catalogStore, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			_, _ = w.Write(published.data)
		case "/catalog.sig":
			_, _ = w.Write([]byte(published.signature + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	store, err := newCatalogStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.publicKey = publicKey
	store.client = server.Client()
	store.catalogURL = server.URL + "/catalog.json"
	store.signatureURL = server.URL + "/catalog.sig"
	return store, privateKey
}

func TestCatalogStoreAcceptsNewerAndRejectsRollbackAndForgery(t *testing.T) {
	published := &signedCatalog{}
	store, privateKey := newTestStore(t, published)
	ctx := context.Background()

	*published = signedTestCatalog(t, privateKey, 20)
	if changed, err := store.Refresh(ctx); err != nil || !changed {
		t.Fatalf("first refresh = %v, %v", changed, err)
	}
	if changed, err := store.Refresh(ctx); err != nil || changed {
		t.Fatalf("same sequence should be a no-op: %v, %v", changed, err)
	}

	*published = signedTestCatalog(t, privateKey, 19)
	if _, err := store.Refresh(ctx); err == nil || !strings.Contains(err.Error(), "older") {
		t.Fatalf("rollback accepted: %v", err)
	}

	_, otherKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	*published = signedTestCatalog(t, otherKey, 30)
	if _, err := store.Refresh(ctx); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("foreign signature accepted: %v", err)
	}
	if current, _, _ := store.Snapshot(); current.Sequence != 20 {
		t.Fatalf("current sequence = %d, want 20", current.Sequence)
	}

	// A restarted service keeps the accepted catalog as its rollback floor.
	restarted, err := newCatalogStore(store.cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	restarted.publicKey = store.publicKey
	if err := restarted.LoadCache(); err != nil {
		t.Fatal(err)
	}
	older := signedTestCatalog(t, privateKey, 19)
	if _, err := restarted.accept(older.data, older.signature); err == nil {
		t.Fatal("rollback accepted after restart")
	}
	if _, ok := restarted.Offer("io.github.taikeid.steam-frame-full-keyboard"); !ok {
		t.Fatal("cached offer not found")
	}
}

func TestCatalogStoreRejectsTamperedCache(t *testing.T) {
	published := &signedCatalog{}
	store, privateKey := newTestStore(t, published)
	*published = signedTestCatalog(t, privateKey, 5)
	if _, err := store.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(store.cacheDir, "catalog.json")
	data, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(data), "Full Keyboard", "Fake Keyboard", 1)
	if err := os.WriteFile(cachePath, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted, err := newCatalogStore(store.cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	restarted.publicKey = store.publicKey
	if err := restarted.LoadCache(); err == nil {
		t.Fatal("tampered cache accepted")
	}
}

func TestParseOfferAction(t *testing.T) {
	for action, want := range map[string]bool{
		"install:io.github.example.tool":     true,
		"update:io.github.example.tool":      true,
		"uninstall:io.github.example.tool":   true,
		"show-script:io.github.example.tool": true,
		"launch:io.github.example.tool":      false,
		"install:":                           false,
		"install":                            false,
	} {
		if _, _, ok := parseOfferAction(action); ok != want {
			t.Errorf("parseOfferAction(%q) ok = %v, want %v", action, ok, want)
		}
	}
}
