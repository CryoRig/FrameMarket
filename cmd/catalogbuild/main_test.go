package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"testing"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

func TestGenerateCatalogProducesVerifiableSequence(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	offersDir := filepath.Join("..", "..", "testdata", "catalog", "offers")
	data, signature, err := generateCatalog(offersDir, 12, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	result, err := catalog.VerifyAndParseCatalog(data, signature, publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if result.Sequence != 12 || len(result.Offers) != 1 {
		t.Fatalf("generated catalog = sequence %d with %d offers", result.Sequence, len(result.Offers))
	}
}

func TestLoadPrivateKeyRejectsInconsistentKey(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_KEY", " "+base64.StdEncoding.EncodeToString(privateKey)+"\r\n")
	if _, err := loadPrivateKey("TEST_KEY"); err != nil {
		t.Fatalf("valid key with surrounding whitespace rejected: %v", err)
	}
	corrupted := append(ed25519.PrivateKey(nil), privateKey...)
	corrupted[63] ^= 1
	t.Setenv("TEST_KEY", base64.StdEncoding.EncodeToString(corrupted))
	if _, err := loadPrivateKey("TEST_KEY"); err == nil {
		t.Fatal("key with mismatched public half accepted")
	}
}

func TestCheckExpectedPublicKey(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkExpectedPublicKey(privateKey, base64.StdEncoding.EncodeToString(publicKey)); err != nil {
		t.Fatal(err)
	}
	otherPublicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkExpectedPublicKey(privateKey, base64.StdEncoding.EncodeToString(otherPublicKey)); err == nil {
		t.Fatal("mismatched public key accepted")
	}
}
