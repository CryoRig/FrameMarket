package catalog

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "catalog", "offers",
		"io.github.taikeid.steam-frame-full-keyboard", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseOfferFixture(t *testing.T) {
	offer, err := ParseOffer(fixture(t, "offer.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if offer.ID != "io.github.taikeid.steam-frame-full-keyboard" {
		t.Fatalf("offer id = %q", offer.ID)
	}
	if offer.Version != "0.20.0" || offer.Source.Commit != "919bdfe8ca1091c84a9dc71f18e6672c12b40e61" {
		t.Fatalf("unexpected pinned version/source: %#v", offer)
	}
	if offer.Install.File != offer.Source.Files[0].Name {
		t.Fatalf("install file %q does not match pinned asset %q", offer.Install.File, offer.Source.Files[0].Name)
	}
}

func TestParseOfferRejectsInvalidPinsAndVariables(t *testing.T) {
	base := strings.ReplaceAll(string(fixture(t, "offer.yaml")), "\r\n", "\n")
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "invalid checksum",
			yaml: strings.Replace(base, "6ee0436bbc4d7ecd3b3cf306a8ef7d9511d3f5b8ec42f0d43c2bfafc5c172fa3", "bad", 1),
		},
		{
			name: "unknown runtime variable",
			yaml: strings.Replace(base, "${WORKDIR}", "${UNKNOWN}", 1),
		},
		{
			name: "unsupported moving source",
			yaml: strings.Replace(base, "type: release", "type: branch", 1),
		},
		{
			name: "multiple yaml documents",
			yaml: base + "\n---\n{}\n",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ParseOffer([]byte(test.yaml)); err == nil {
				t.Fatal("ParseOffer() accepted invalid offer")
			}
		})
	}
}

func TestParseOfferValidatesAppImageTargetAndScriptSteps(t *testing.T) {
	base := strings.ReplaceAll(string(fixture(t, "offer.yaml")), "\r\n", "\n")
	appImage := strings.Replace(base, "method: archive", "method: appimage", 1)
	if _, err := ParseOffer([]byte(appImage)); err == nil || !strings.Contains(err.Error(), "install.target") {
		t.Fatalf("AppImage without target accepted: %v", err)
	}
	appImage = strings.Replace(appImage, "  file: framekeyboard-0.20.0-aarch64.tar.gz\n", "  file: framekeyboard-0.20.0-aarch64.tar.gz\n  target: ${HOME}/Applications/FrameKeyboard.AppImage\n", 1)
	if _, err := ParseOffer([]byte(appImage)); err != nil {
		t.Fatalf("valid AppImage offer rejected: %v", err)
	}
	escapedTarget := strings.Replace(appImage, "${HOME}/Applications/FrameKeyboard.AppImage", "${HOME}/../outside.AppImage", 1)
	if _, err := ParseOffer([]byte(escapedTarget)); err == nil {
		t.Fatal("AppImage target outside HOME accepted")
	}

	script := strings.Replace(base, "method: archive", "method: script", 1)
	if _, err := ParseOffer([]byte(script)); err != nil {
		t.Fatalf("script offer with install steps rejected: %v", err)
	}
	scriptWithoutSteps := strings.Replace(script, `  steps:
    - explain: Installs for your user, adds a desktop launcher, and does not enable autostart or modify Steam files.
      run: [/usr/bin/bash, install.sh]
      cwd: "${WORKDIR}/framekeyboard-0.20.0-aarch64"
`, "", 1)
	if _, err := ParseOffer([]byte(scriptWithoutSteps)); err == nil {
		t.Fatal("script offer without install steps accepted")
	}
}

func TestValidateFlatpakOfferRequiresMatchingPinnedApp(t *testing.T) {
	offer, err := ParseOffer(fixture(t, "offer.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	offer.Source = Source{Type: "flatpak", App: "org.example.Tool"}
	offer.Install = Install{
		Method: "flatpak", App: "org.example.Tool", Commit: strings.Repeat("a", 64),
	}
	offer.Detect = Detect{Type: "flatpak", App: "org.example.Tool"}
	if err := ValidateOffer(offer); err != nil {
		t.Fatalf("valid pinned Flatpak offer rejected: %v", err)
	}
	offer.Source.Remote = "https://example.com/repo.flatpakrepo"
	if err := ValidateOffer(offer); err == nil || !strings.Contains(err.Error(), "install.remote") {
		t.Fatalf("Flatpak repository URL without a configured remote name accepted: %v", err)
	}
	offer.Install.Remote = "community"
	if err := ValidateOffer(offer); err != nil {
		t.Fatalf("Flatpak offer with an explicit remote name rejected: %v", err)
	}
	offer.Source.Remote = ""
	offer.Install.Remote = ""
	offer.Install.Commit = "moving"
	if err := ValidateOffer(offer); err == nil || !strings.Contains(err.Error(), "install.commit") {
		t.Fatalf("Flatpak offer without full commit pin accepted: %v", err)
	}
	offer.Install.Commit = strings.Repeat("a", 64)
	offer.Detect.App = "org.example.Other"
	if err := ValidateOffer(offer); err == nil || !strings.Contains(err.Error(), "app ids must match") {
		t.Fatalf("Flatpak app mismatch accepted: %v", err)
	}
}

func TestValidateWizardOfferRequiresPreparedInputAndRunCommand(t *testing.T) {
	offer, err := ParseOffer(fixture(t, "offer.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	offer.Install = Install{Method: "wizard", Run: []string{"wizard"}}
	if err := ValidateOffer(offer); err == nil || !strings.Contains(err.Error(), "pinned file or preparation steps") {
		t.Fatalf("wizard without prepared input accepted: %v", err)
	}
	offer.Install.Steps = []Step{{Run: []string{"prepare"}}}
	if err := ValidateOffer(offer); err != nil {
		t.Fatalf("wizard with preparation step rejected: %v", err)
	}
	offer.Install.Run = nil
	if err := ValidateOffer(offer); err == nil || !strings.Contains(err.Error(), "install.run") {
		t.Fatalf("wizard without run command accepted: %v", err)
	}
}

func TestParseCompatibilityAllowsOptionalIncompatibilities(t *testing.T) {
	compat, err := ParseCompatibility([]byte("reports: []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(compat.IncompatibleWith) != 0 || len(compat.Reports) != 0 {
		t.Fatalf("unexpected compatibility data: %#v", compat)
	}

	compat, err = ParseCompatibility([]byte("incompatible_with:\n  - id: io.github.other.tool\n    reason: Both replace the same keyboard.\nreports: []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(compat.IncompatibleWith) != 1 {
		t.Fatalf("incompatible_with = %#v", compat.IncompatibleWith)
	}
	if compat.IncompatibleWith[0].ID != "io.github.other.tool" {
		t.Fatalf("incompatible offer id = %q", compat.IncompatibleWith[0].ID)
	}
}

func TestParseCompatibilityReportUsesSteamOSSemver(t *testing.T) {
	compat, err := ParseCompatibility([]byte(`reports:
  - status: tested
    version: 1.4.2
    steamos: 0.5.11
    build: "20261201.6121205"
    steam_client: "1796257707"
    date: 2026-12-04
`))
	if err != nil {
		t.Fatal(err)
	}
	report := compat.Reports[0]
	if report.SteamOS != "0.5.11" || report.Build != "20261201.6121205" || report.SteamClient != "1796257707" {
		t.Fatalf("unexpected compatibility report: %#v", report)
	}
}

func TestValidateCatalogRejectsDuplicateOfferIDs(t *testing.T) {
	offer, err := ParseOffer(fixture(t, "offer.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	err = ValidateCatalog(Catalog{Schema: 1, Sequence: 1, Offers: []Offer{offer, offer}})
	if err == nil || !strings.Contains(err.Error(), "duplicate offer id") {
		t.Fatalf("ValidateCatalog() error = %v, want duplicate id", err)
	}
}

func TestCatalogValidatesReplacementAndIncompatibilityLinks(t *testing.T) {
	oldOffer, err := ParseOffer(fixture(t, "offer.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	oldOffer.ID = "io.github.example.old"
	oldOffer.Status = "replaced"
	oldOffer.ReplacedBy = &Replacement{ID: "io.github.example.new"}
	newOffer := oldOffer
	newOffer.ID = "io.github.example.new"
	newOffer.Status = "active"
	newOffer.ReplacedBy = nil
	newOffer.Replaces = []Replacement{{ID: oldOffer.ID, Takeover: "manual"}}

	catalogData := Catalog{
		Schema:   1,
		Sequence: 1,
		Offers:   []Offer{oldOffer, newOffer},
		Compatibility: map[string]Compatibility{
			oldOffer.ID: {
				IncompatibleWith: []Incompatibility{{ID: newOffer.ID}},
				Reports:          []CompatibilityReport{},
			},
		},
	}
	if err := ValidateCatalog(catalogData); err != nil {
		t.Fatalf("valid reciprocal links rejected: %v", err)
	}

	catalogData.Offers[1].Replaces = nil
	if err := ValidateCatalog(catalogData); err == nil || !strings.Contains(err.Error(), "does not list") {
		t.Fatalf("non-reciprocal replacement accepted: %v", err)
	}

	catalogData.Offers[1].Replaces = []Replacement{{ID: oldOffer.ID, Takeover: "manual"}}
	catalogData.Offers[1].ReplacedBy = &Replacement{ID: oldOffer.ID}
	catalogData.Offers[0].Replaces = []Replacement{{ID: newOffer.ID, Takeover: "manual"}}
	if err := ValidateCatalog(catalogData); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("replacement cycle accepted: %v", err)
	}

	catalogData.Offers[1].ReplacedBy = nil
	catalogData.Offers[0].Replaces = nil
	catalogData.Offers[0].ReplacedBy = nil
	catalogData.Compatibility[oldOffer.ID] = Compatibility{
		IncompatibleWith: []Incompatibility{{ID: "io.github.missing.tool"}},
		Reports:          []CompatibilityReport{},
	}
	if err := ValidateCatalog(catalogData); err == nil || !strings.Contains(err.Error(), "unknown incompatible offer") {
		t.Fatalf("unknown incompatible offer accepted: %v", err)
	}
}

func TestLoadOffersAndSignedCatalogRoundTrip(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "catalog", "offers")
	catalogData, err := LoadOffers(root)
	if err != nil {
		t.Fatal(err)
	}
	catalogData.Sequence = 7
	data, err := MarshalCatalog(catalogData)
	if err != nil {
		t.Fatal(err)
	}

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := SignCatalog(data, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := VerifyAndParseCatalog(data, signature, publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Sequence != 7 || len(parsed.Offers) != 1 {
		t.Fatalf("unexpected signed catalog: sequence=%d offers=%d", parsed.Sequence, len(parsed.Offers))
	}
	if err := VerifyCatalogSignature(bytes.Replace(data, []byte("0.20.0"), []byte("0.20.1"), 1), signature, publicKey); err == nil {
		t.Fatal("VerifyCatalogSignature() accepted modified catalog data")
	}
}

func TestCompatibilityBadgeMatchesOfferVersionAndSteamOS(t *testing.T) {
	offer := Offer{Version: "1.2.0"}
	reports := Compatibility{Reports: []CompatibilityReport{
		{Status: "tested", Version: "1.1.0", SteamOS: "0.5.11", Date: "2026-11-01"},
		{Status: "tested", Version: "1.2.0", SteamOS: "0.5.10", Date: "2026-11-10"},
		{Status: "broken", Version: "1.2.0", SteamOS: "0.5.11", Date: "2026-11-20", Notes: "crashes"},
		{Status: "caveats", Version: "1.2.0", SteamOS: "0.5.11", Date: "2026-11-15"},
	}}

	badge := CompatibilityBadge(offer, reports, "0.5.11")
	if badge.Status != "broken" || !badge.Blocked || badge.Hint != "crashes" {
		t.Fatalf("newest exact report should block: %+v", badge)
	}
	badge = CompatibilityBadge(offer, reports, "0.5.12")
	if badge.Status != "untested" || badge.Blocked || !strings.Contains(badge.Hint, "broken on SteamOS 0.5.11") {
		t.Fatalf("other SteamOS should be untested with newest same-version hint: %+v", badge)
	}
	badge = CompatibilityBadge(Offer{Version: "2.0.0"}, reports, "0.5.11")
	if badge.Status != "untested" || badge.Blocked || !strings.Contains(badge.Hint, "version 1.2.0") {
		t.Fatalf("new offer version should be untested with older-version hint: %+v", badge)
	}
	if badge := CompatibilityBadge(offer, reports, ""); badge.Status != "untested" || badge.Blocked {
		t.Fatalf("unknown SteamOS must not match reports: %+v", badge)
	}
}

func TestCatalogConflictsAreSymmetric(t *testing.T) {
	catalogData := Catalog{Compatibility: map[string]Compatibility{
		"io.github.example.a": {IncompatibleWith: []Incompatibility{{ID: "io.github.example.b", Reason: "same hotkey"}}},
	}}
	if conflicts := catalogData.Conflicts("io.github.example.b"); len(conflicts) != 1 ||
		conflicts[0].ID != "io.github.example.a" || conflicts[0].Reason != "same hotkey" {
		t.Fatalf("reverse conflict missing: %+v", conflicts)
	}
	if conflicts := catalogData.Conflicts("io.github.example.a"); len(conflicts) != 1 || conflicts[0].ID != "io.github.example.b" {
		t.Fatalf("forward conflict missing: %+v", conflicts)
	}
}
