package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: offercheck <offer-directory-or-file> [...]")
		os.Exit(2)
	}
	for _, root := range os.Args[1:] {
		if err := checkPath(root); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

func checkPath(root string) error {
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("%s: %w", root, err)
	}
	if !info.IsDir() {
		if filepath.Base(root) == "compat.yaml" {
			return checkCompatibility(root)
		}
		return checkOffer(root)
	}
	loaded, err := catalog.LoadOffers(root)
	if err != nil {
		return err
	}
	for _, offer := range loaded.Offers {
		fmt.Printf("valid offer %s\n", offer.ID)
		if _, ok := loaded.Compatibility[offer.ID]; ok {
			fmt.Printf("valid compatibility data for %s\n", offer.ID)
		}
	}
	return nil
}

func checkOffer(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	offer, err := catalog.ParseOffer(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if filepath.Base(filepath.Dir(path)) != offer.ID {
		return fmt.Errorf("%s: directory name must match offer id %q", path, offer.ID)
	}
	fmt.Printf("%s: valid offer %s\n", path, offer.ID)
	return nil
}

func checkCompatibility(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := catalog.ParseCompatibility(data); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	fmt.Printf("%s: valid compatibility data\n", path)
	return nil
}
