package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

func main() {
	offersDir := flag.String("offers", "offers", "directory containing offer folders")
	sequence := flag.Int64("sequence", 0, "monotonically increasing catalog sequence")
	output := flag.String("out", "catalog.json", "output catalog JSON path")
	signatureOutput := flag.String("signature-out", "catalog.sig", "output signature path")
	privateKeyEnv := flag.String("private-key-env", "FRAMEMARKET_CATALOG_PRIVATE_KEY", "environment variable containing the base64 Ed25519 private key")
	expectedPublicKey := flag.String("expect-public-key", "", "fail unless the private key matches this base64 Ed25519 public key")
	flag.Parse()

	if *sequence < 1 {
		fatalf("sequence must be positive")
	}
	privateKey, err := loadPrivateKey(*privateKeyEnv)
	if err != nil {
		fatalf("%v", err)
	}
	if err := checkExpectedPublicKey(privateKey, *expectedPublicKey); err != nil {
		fatalf("%v", err)
	}
	jsonData, signature, err := generateCatalog(*offersDir, *sequence, privateKey)
	if err != nil {
		fatalf("generate signed catalog: %v", err)
	}
	if err := writeOutput(*output, jsonData); err != nil {
		fatalf("write catalog: %v", err)
	}
	if err := writeOutput(*signatureOutput, []byte(signature+"\n")); err != nil {
		fatalf("write signature: %v", err)
	}
	publicKey := privateKey.Public().(ed25519.PublicKey)
	var catalogData catalog.Catalog
	if err := json.Unmarshal(jsonData, &catalogData); err != nil {
		fatalf("read generated catalog metadata: %v", err)
	}
	fmt.Printf("Published sequence %d with %d offers\n", catalogData.Sequence, len(catalogData.Offers))
	fmt.Printf("Ed25519 public key (base64): %s\n", base64.StdEncoding.EncodeToString(publicKey))
}

func generateCatalog(offersDir string, sequence int64, privateKey ed25519.PrivateKey) ([]byte, string, error) {
	catalogData, err := catalog.LoadOffers(offersDir)
	if err != nil {
		return nil, "", fmt.Errorf("load offers: %w", err)
	}
	catalogData.Sequence = sequence
	jsonData, err := catalog.MarshalCatalog(catalogData)
	if err != nil {
		return nil, "", fmt.Errorf("build catalog: %w", err)
	}
	signature, err := catalog.SignCatalog(jsonData, privateKey)
	if err != nil {
		return nil, "", fmt.Errorf("sign catalog: %w", err)
	}
	return jsonData, signature, nil
}

func loadPrivateKey(environment string) (ed25519.PrivateKey, error) {
	encoded := strings.TrimSpace(os.Getenv(environment))
	if encoded == "" {
		return nil, fmt.Errorf("environment variable %s is required", environment)
	}
	key, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", environment, err)
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%s must contain a base64-encoded %d-byte Ed25519 private key", environment, ed25519.PrivateKeySize)
	}
	privateKey := ed25519.PrivateKey(key)
	// The 64-byte form embeds the public key; reject keys whose halves disagree.
	derived := ed25519.NewKeyFromSeed(privateKey.Seed())
	if !bytes.Equal(derived, privateKey) {
		return nil, fmt.Errorf("%s is inconsistent: its public half does not match its seed", environment)
	}
	return privateKey, nil
}

func checkExpectedPublicKey(privateKey ed25519.PrivateKey, expected string) error {
	if expected == "" {
		return nil
	}
	actual := base64.StdEncoding.EncodeToString(privateKey.Public().(ed25519.PublicKey))
	if actual != strings.TrimSpace(expected) {
		return fmt.Errorf("signing key does not match expected public key %s", expected)
	}
	return nil
}

func writeOutput(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".framemarket-catalog-*")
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

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
