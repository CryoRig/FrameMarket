package catalog

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

func LoadOffers(root string) (Catalog, error) {
	info, err := os.Stat(root)
	if err != nil {
		return Catalog{}, err
	}
	if !info.IsDir() {
		return Catalog{}, fmt.Errorf("%s is not a directory", root)
	}

	result := Catalog{
		Schema:        1,
		Sequence:      1,
		Compatibility: make(map[string]Compatibility),
	}
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || filepath.Base(path) != "offer.yaml" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		offer, err := ParseOffer(data)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if filepath.Base(filepath.Dir(path)) != offer.ID {
			return fmt.Errorf("%s: directory name must match offer id %q", path, offer.ID)
		}
		result.Offers = append(result.Offers, offer)

		compatPath := filepath.Join(filepath.Dir(path), "compat.yaml")
		compatData, err := os.ReadFile(compatPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		compatibility, err := ParseCompatibility(compatData)
		if err != nil {
			return fmt.Errorf("%s: %w", compatPath, err)
		}
		result.Compatibility[offer.ID] = compatibility
		return nil
	})
	if err != nil {
		return Catalog{}, err
	}
	sort.Slice(result.Offers, func(i, j int) bool {
		return result.Offers[i].ID < result.Offers[j].ID
	})
	if err := ValidateCatalog(result); err != nil {
		return Catalog{}, err
	}
	return result, nil
}

func MarshalCatalog(catalog Catalog) ([]byte, error) {
	if err := ValidateCatalog(catalog); err != nil {
		return nil, err
	}
	sort.Slice(catalog.Offers, func(i, j int) bool {
		return catalog.Offers[i].ID < catalog.Offers[j].ID
	})
	data, err := json.MarshalIndent(catalog, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode catalog JSON: %w", err)
	}
	return append(data, '\n'), nil
}

func ParseCatalog(data []byte) (Catalog, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var catalog Catalog
	if err := decoder.Decode(&catalog); err != nil {
		return Catalog{}, fmt.Errorf("decode catalog JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return Catalog{}, errors.New("multiple JSON values are not allowed")
	} else if !errors.Is(err, io.EOF) {
		return Catalog{}, fmt.Errorf("decode trailing catalog JSON: %w", err)
	}
	if err := ValidateCatalog(catalog); err != nil {
		return Catalog{}, err
	}
	return catalog, nil
}

func SignCatalog(data []byte, privateKey ed25519.PrivateKey) (string, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("Ed25519 private key must be %d bytes", ed25519.PrivateKeySize)
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, data)), nil
}

func VerifyCatalogSignature(data []byte, signature string, publicKey ed25519.PublicKey) error {
	if len(publicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("Ed25519 public key must be %d bytes", ed25519.PublicKeySize)
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(signature)
	if err != nil {
		return fmt.Errorf("decode catalog signature: %w", err)
	}
	if len(decoded) != ed25519.SignatureSize {
		return fmt.Errorf("Ed25519 signature must be %d bytes", ed25519.SignatureSize)
	}
	if !ed25519.Verify(publicKey, data, decoded) {
		return errors.New("catalog signature is invalid")
	}
	return nil
}

func VerifyAndParseCatalog(data []byte, signature string, publicKey ed25519.PublicKey) (Catalog, error) {
	if err := VerifyCatalogSignature(data, signature, publicKey); err != nil {
		return Catalog{}, err
	}
	return ParseCatalog(data)
}
