package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

const maxDownloadSize = 16 << 20

func main() {
	catalogSource := flag.String("catalog", "catalog.json", "catalog JSON path or https URL")
	signatureSource := flag.String("signature", "catalog.sig", "catalog signature path or https URL")
	publicKeyText := flag.String("public-key", "", "base64 Ed25519 public key")
	flag.Parse()

	publicKey, err := parsePublicKey(*publicKeyText)
	if err != nil {
		fatalf("%v", err)
	}
	data, err := readSource(*catalogSource)
	if err != nil {
		fatalf("read catalog: %v", err)
	}
	signature, err := readSource(*signatureSource)
	if err != nil {
		fatalf("read signature: %v", err)
	}
	result, err := catalog.VerifyAndParseCatalog(data, strings.TrimSpace(string(signature)), publicKey)
	if err != nil {
		fatalf("verify catalog: %v", err)
	}
	fmt.Printf("Signature valid: sequence %d, %d offers\n", result.Sequence, len(result.Offers))
	for _, offer := range result.Offers {
		fmt.Printf("  %s %s (%s)\n", offer.ID, offer.Version, offer.Stage)
	}
}

func parsePublicKey(encoded string) (ed25519.PublicKey, error) {
	if encoded == "" {
		return nil, errors.New("--public-key is required")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("decode public key: %w", err)
	}
	if len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("public key must be %d bytes", ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(key), nil
}

func readSource(source string) ([]byte, error) {
	if strings.HasPrefix(source, "http://") {
		return nil, errors.New("only https URLs are allowed")
	}
	if !strings.HasPrefix(source, "https://") {
		return os.ReadFile(source)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Get(source)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", source, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDownloadSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDownloadSize {
		return nil, fmt.Errorf("%s exceeds %d bytes", source, maxDownloadSize)
	}
	return data, nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
