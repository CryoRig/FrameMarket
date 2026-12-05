package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	offerIDPattern       = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	repoPattern          = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	commitPattern        = regexp.MustCompile(`^[a-f0-9]{40}$`)
	flatpakCommitPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	flatpakIDPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]+$`)
	flatpakNamePattern   = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	flatpakBranchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	hashPattern          = regexp.MustCompile(`^[a-f0-9]{64}$`)
	versionPattern       = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$`)
	variablePattern      = regexp.MustCompile(`\$\{([^}]+)\}`)
	categoryPattern      = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	githubPattern        = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

var allowedVariables = map[string]bool{
	"HOME": true, "WORKDIR": true, "VERSION": true, "OFFER_DATA": true,
}

type Offer struct {
	Schema      int           `yaml:"schema" json:"schema"`
	ID          string        `yaml:"id" json:"id"`
	Name        string        `yaml:"name" json:"name"`
	Summary     string        `yaml:"summary" json:"summary"`
	Description string        `yaml:"description" json:"description"`
	Author      Author        `yaml:"author" json:"author"`
	License     string        `yaml:"license" json:"license"`
	Homepage    string        `yaml:"homepage" json:"homepage"`
	Categories  []string      `yaml:"categories" json:"categories"`
	Arch        string        `yaml:"arch" json:"arch"`
	Stage       string        `yaml:"stage" json:"stage"`
	Version     string        `yaml:"version" json:"version"`
	Status      string        `yaml:"status,omitempty" json:"status,omitempty"`
	Source      Source        `yaml:"source" json:"source"`
	Install     Install       `yaml:"install" json:"install"`
	Detect      Detect        `yaml:"detect" json:"detect"`
	Actions     Actions       `yaml:"actions,omitempty" json:"actions,omitempty"`
	Permissions Permissions   `yaml:"permissions" json:"permissions"`
	ReplacedBy  *Replacement  `yaml:"replaced_by,omitempty" json:"replaced_by,omitempty"`
	Replaces    []Replacement `yaml:"replaces,omitempty" json:"replaces,omitempty"`
}

type Author struct {
	Name   string `yaml:"name" json:"name"`
	GitHub string `yaml:"github" json:"github"`
}

type Source struct {
	Type   string       `yaml:"type" json:"type"`
	Repo   string       `yaml:"repo,omitempty" json:"repo,omitempty"`
	Tag    string       `yaml:"tag,omitempty" json:"tag,omitempty"`
	Commit string       `yaml:"commit,omitempty" json:"commit,omitempty"`
	Files  []SourceFile `yaml:"files,omitempty" json:"files,omitempty"`
	Remote string       `yaml:"remote,omitempty" json:"remote,omitempty"`
	App    string       `yaml:"app,omitempty" json:"app,omitempty"`
	Branch string       `yaml:"branch,omitempty" json:"branch,omitempty"`
	Scope  string       `yaml:"scope,omitempty" json:"scope,omitempty"`
}

type SourceFile struct {
	Name   string `yaml:"name" json:"name"`
	URL    string `yaml:"url" json:"url"`
	SHA256 string `yaml:"sha256" json:"sha256"`
	Size   int64  `yaml:"size" json:"size"`
}

type Install struct {
	Method          string   `yaml:"method" json:"method"`
	File            string   `yaml:"file,omitempty" json:"file,omitempty"`
	Target          string   `yaml:"target,omitempty" json:"target,omitempty"`
	StripComponents int      `yaml:"strip_components,omitempty" json:"strip_components,omitempty"`
	Steps           []Step   `yaml:"steps,omitempty" json:"steps,omitempty"`
	Run             []string `yaml:"run,omitempty" json:"run,omitempty"`
	Remote          string   `yaml:"remote,omitempty" json:"remote,omitempty"`
	App             string   `yaml:"app,omitempty" json:"app,omitempty"`
	Branch          string   `yaml:"branch,omitempty" json:"branch,omitempty"`
	Commit          string   `yaml:"commit,omitempty" json:"commit,omitempty"`
	Scope           string   `yaml:"scope,omitempty" json:"scope,omitempty"`
}

type Step struct {
	Explain string   `yaml:"explain,omitempty" json:"explain,omitempty"`
	Run     []string `yaml:"run" json:"run"`
	CWD     string   `yaml:"cwd,omitempty" json:"cwd,omitempty"`
	Admin   bool     `yaml:"admin,omitempty" json:"admin,omitempty"`
}

type Detect struct {
	Type    string        `yaml:"type" json:"type"`
	Path    string        `yaml:"path,omitempty" json:"path,omitempty"`
	App     string        `yaml:"app,omitempty" json:"app,omitempty"`
	Run     []string      `yaml:"run,omitempty" json:"run,omitempty"`
	Version *VersionCheck `yaml:"version,omitempty" json:"version,omitempty"`
}

type VersionCheck struct {
	Run   []string `yaml:"run" json:"run"`
	Match string   `yaml:"match" json:"match"`
}

type Actions struct {
	Uninstall *Action        `yaml:"uninstall,omitempty" json:"uninstall,omitempty"`
	Launch    *CommandAction `yaml:"launch,omitempty" json:"launch,omitempty"`
	Configure *CommandAction `yaml:"configure,omitempty" json:"configure,omitempty"`
	Update    *Action        `yaml:"update,omitempty" json:"update,omitempty"`
}

type Action struct {
	Steps       []Step `yaml:"steps,omitempty" json:"steps,omitempty"`
	Manual      string `yaml:"manual,omitempty" json:"manual,omitempty"`
	Unsupported bool   `yaml:"unsupported,omitempty" json:"unsupported,omitempty"`
}

type CommandAction struct {
	Run         []string `yaml:"run,omitempty" json:"run,omitempty"`
	Steps       []Step   `yaml:"steps,omitempty" json:"steps,omitempty"`
	Manual      string   `yaml:"manual,omitempty" json:"manual,omitempty"`
	Unsupported bool     `yaml:"unsupported,omitempty" json:"unsupported,omitempty"`
}

type Permissions struct {
	Admin                  *bool  `yaml:"admin" json:"admin"`
	BackgroundService      *bool  `yaml:"background_service" json:"background_service"`
	DownloadsDuringInstall *bool  `yaml:"downloads_during_install" json:"downloads_during_install"`
	Notes                  string `yaml:"notes" json:"notes"`
}

type Replacement struct {
	ID       string `yaml:"id" json:"id"`
	Reason   string `yaml:"reason,omitempty" json:"reason,omitempty"`
	Date     string `yaml:"date,omitempty" json:"date,omitempty"`
	Takeover string `yaml:"takeover,omitempty" json:"takeover,omitempty"`
	Notes    string `yaml:"notes,omitempty" json:"notes,omitempty"`
}

type Compatibility struct {
	IncompatibleWith []Incompatibility     `yaml:"incompatible_with,omitempty" json:"incompatible_with,omitempty"`
	Reports          []CompatibilityReport `yaml:"reports" json:"reports"`
}

type Incompatibility struct {
	ID     string `yaml:"id" json:"id"`
	Reason string `yaml:"reason,omitempty" json:"reason,omitempty"`
	Report int    `yaml:"report,omitempty" json:"report,omitempty"`
}

type CompatibilityReport struct {
	Status      string `yaml:"status" json:"status"`
	Version     string `yaml:"version" json:"version"`
	SteamOS     string `yaml:"steamos" json:"steamos"`
	Build       string `yaml:"build,omitempty" json:"build,omitempty"`
	SteamClient string `yaml:"steam_client,omitempty" json:"steam_client,omitempty"`
	Date        string `yaml:"date" json:"date"`
	Notes       string `yaml:"notes,omitempty" json:"notes,omitempty"`
	Report      int    `yaml:"report,omitempty" json:"report,omitempty"`
}

type Catalog struct {
	Schema        int                      `json:"schema"`
	Sequence      int64                    `json:"sequence"`
	Offers        []Offer                  `json:"offers"`
	Compatibility map[string]Compatibility `json:"compatibility,omitempty"`
}

func ParseOffer(data []byte) (Offer, error) {
	var offer Offer
	if err := decodeStrict(data, &offer); err != nil {
		return Offer{}, err
	}
	if err := ValidateOffer(offer); err != nil {
		return Offer{}, err
	}
	return offer, nil
}

func ParseCompatibility(data []byte) (Compatibility, error) {
	var compatibility Compatibility
	if err := decodeStrict(data, &compatibility); err != nil {
		return Compatibility{}, err
	}
	if err := ValidateCompatibility(compatibility); err != nil {
		return Compatibility{}, err
	}
	return compatibility, nil
}

func decodeStrict(data []byte, target any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode YAML: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return errors.New("multiple YAML documents are not allowed")
	} else if !errors.Is(err, io.EOF) {
		return fmt.Errorf("decode trailing YAML document: %w", err)
	}
	return nil
}

func ValidateOffer(offer Offer) error {
	if offer.Schema != 1 {
		return errors.New("schema must be 1")
	}
	if !offerIDPattern.MatchString(offer.ID) {
		return errors.New("id must be a lowercase, reverse-domain identifier")
	}
	if err := requiredText("name", offer.Name, 80); err != nil {
		return err
	}
	if err := requiredText("summary", offer.Summary, 180); err != nil {
		return err
	}
	if strings.TrimSpace(offer.Description) == "" {
		return errors.New("description must not be empty")
	}
	if strings.TrimSpace(offer.Author.Name) == "" || !githubPattern.MatchString(offer.Author.GitHub) {
		return errors.New("author.name and a valid author.github are required")
	}
	if strings.TrimSpace(offer.License) == "" {
		return errors.New("license is required")
	}
	if strings.TrimSpace(offer.Permissions.Notes) == "" {
		return errors.New("permissions.notes must not be empty")
	}
	if err := validateHTTPSURL("homepage", offer.Homepage); err != nil {
		return err
	}
	if len(offer.Categories) == 0 {
		return errors.New("at least one category is required")
	}
	categories := make(map[string]bool, len(offer.Categories))
	for _, category := range offer.Categories {
		if !categoryPattern.MatchString(category) || categories[category] {
			return fmt.Errorf("invalid or duplicate category %q", category)
		}
		categories[category] = true
	}
	if offer.Arch != "aarch64" && offer.Arch != "x86_64" {
		return fmt.Errorf("unsupported arch %q", offer.Arch)
	}
	if offer.Stage != "auto" && offer.Stage != "alpha" && offer.Stage != "beta" && offer.Stage != "rc" && offer.Stage != "stable" {
		return fmt.Errorf("unsupported stage %q", offer.Stage)
	}
	if !versionPattern.MatchString(offer.Version) {
		return fmt.Errorf("version %q is not semver-style", offer.Version)
	}
	if offer.Status != "" && offer.Status != "active" && offer.Status != "replaced" && offer.Status != "withdrawn" {
		return fmt.Errorf("unsupported status %q", offer.Status)
	}
	if err := validateSource(offer.Source); err != nil {
		return err
	}
	if err := validateInstall(offer.Install, offer.Source); err != nil {
		return err
	}
	if err := validateDetect(offer.Detect); err != nil {
		return err
	}
	if offer.Install.Method == "flatpak" &&
		(offer.Detect.Type != "flatpak" || offer.Detect.App != offer.Install.App ||
			offer.Source.App != offer.Install.App) {
		return errors.New("flatpak install, source, and detection app ids must match")
	}
	if offer.Install.Method == "flatpak" && offer.Source.Branch != "" &&
		offer.Install.Branch != "" && offer.Source.Branch != offer.Install.Branch {
		return errors.New("flatpak source.branch and install.branch must match")
	}
	if offer.Detect.Type == "flatpak" && offer.Install.Method != "flatpak" {
		return errors.New("flatpak detection requires a flatpak install method")
	}
	if err := validateActions(offer.Actions); err != nil {
		return err
	}
	if offer.Permissions.Admin == nil || offer.Permissions.BackgroundService == nil ||
		offer.Permissions.DownloadsDuringInstall == nil {
		return errors.New("permissions.admin, background_service, and downloads_during_install must be explicit")
	}
	if offer.ReplacedBy != nil {
		if err := validateReplacement(*offer.ReplacedBy, false); err != nil {
			return fmt.Errorf("replaced_by: %w", err)
		}
	}
	for index, replacement := range offer.Replaces {
		if err := validateReplacement(replacement, true); err != nil {
			return fmt.Errorf("replaces[%d]: %w", index, err)
		}
	}
	return nil
}

func ValidateCatalog(catalog Catalog) error {
	if catalog.Schema != 1 {
		return errors.New("catalog schema must be 1")
	}
	if catalog.Sequence < 1 {
		return errors.New("catalog sequence must be positive")
	}
	if len(catalog.Offers) == 0 {
		return errors.New("catalog must contain at least one offer")
	}
	seen := make(map[string]bool, len(catalog.Offers))
	for index, offer := range catalog.Offers {
		if err := ValidateOffer(offer); err != nil {
			return fmt.Errorf("offers[%d] (%s): %w", index, offer.ID, err)
		}
		if seen[offer.ID] {
			return fmt.Errorf("duplicate offer id %q", offer.ID)
		}
		seen[offer.ID] = true
	}
	offersByID := make(map[string]Offer, len(catalog.Offers))
	for _, offer := range catalog.Offers {
		offersByID[offer.ID] = offer
	}
	for id, compatibility := range catalog.Compatibility {
		if !seen[id] {
			return fmt.Errorf("compatibility data references unknown offer %q", id)
		}
		if err := ValidateCompatibility(compatibility); err != nil {
			return fmt.Errorf("compatibility for %s: %w", id, err)
		}
		for _, incompatible := range compatibility.IncompatibleWith {
			if incompatible.ID == id {
				return fmt.Errorf("offer %s cannot be incompatible with itself", id)
			}
			if !seen[incompatible.ID] {
				return fmt.Errorf("offer %s references unknown incompatible offer %q", id, incompatible.ID)
			}
		}
	}
	for _, offer := range catalog.Offers {
		if offer.ReplacedBy != nil {
			successor, exists := offersByID[offer.ReplacedBy.ID]
			if !exists {
				return fmt.Errorf("offer %s references unknown replacement %q", offer.ID, offer.ReplacedBy.ID)
			}
			if !offerListsReplacement(successor.Replaces, offer.ID) {
				return fmt.Errorf("replacement %s does not list %s in replaces", successor.ID, offer.ID)
			}
		}
		for _, replacement := range offer.Replaces {
			predecessor, exists := offersByID[replacement.ID]
			if !exists {
				return fmt.Errorf("offer %s replaces unknown offer %q", offer.ID, replacement.ID)
			}
			if predecessor.ReplacedBy == nil || predecessor.ReplacedBy.ID != offer.ID {
				return fmt.Errorf("offer %s is not named by %s.replaced_by", offer.ID, predecessor.ID)
			}
		}
	}
	for _, offer := range catalog.Offers {
		visited := map[string]bool{}
		current := offer
		for current.ReplacedBy != nil {
			if visited[current.ID] {
				return fmt.Errorf("replacement cycle includes offer %s", current.ID)
			}
			visited[current.ID] = true
			next, exists := offersByID[current.ReplacedBy.ID]
			if !exists {
				break
			}
			current = next
		}
	}
	return nil
}

func ValidateCompatibility(compatibility Compatibility) error {
	seen := make(map[string]bool, len(compatibility.IncompatibleWith))
	for _, incompatibility := range compatibility.IncompatibleWith {
		if !offerIDPattern.MatchString(incompatibility.ID) || seen[incompatibility.ID] {
			return fmt.Errorf("invalid or duplicate incompatible offer id %q", incompatibility.ID)
		}
		if incompatibility.Report < 0 {
			return fmt.Errorf("incompatibility for %s has a negative report number", incompatibility.ID)
		}
		seen[incompatibility.ID] = true
	}
	for index, report := range compatibility.Reports {
		if report.Status != "tested" && report.Status != "caveats" && report.Status != "broken" {
			return fmt.Errorf("reports[%d]: unsupported status %q", index, report.Status)
		}
		if !versionPattern.MatchString(report.Version) || !versionPattern.MatchString(report.SteamOS) {
			return fmt.Errorf("reports[%d]: version and steamos must be semver-style", index)
		}
		if _, err := time.Parse("2006-01-02", report.Date); err != nil {
			return fmt.Errorf("reports[%d]: date must use YYYY-MM-DD", index)
		}
		if report.Report < 0 {
			return fmt.Errorf("reports[%d]: report number must not be negative", index)
		}
		if report.Report < 0 {
			return fmt.Errorf("reports[%d]: report number must not be negative", index)
		}
	}
	return nil
}

func validateSource(source Source) error {
	switch source.Type {
	case "release", "tag", "commit":
		if !repoPattern.MatchString(source.Repo) {
			return fmt.Errorf("source.repo %q must be owner/repository", source.Repo)
		}
		if source.Type != "commit" && strings.TrimSpace(source.Tag) == "" {
			return fmt.Errorf("source.tag is required for %s sources", source.Type)
		}
		if !commitPattern.MatchString(source.Commit) {
			return errors.New("source.commit must be a full 40-character commit SHA")
		}
		if source.Type == "release" && len(source.Files) == 0 {
			return errors.New("release sources must declare at least one pinned file")
		}
		if source.Type == "commit" && source.Tag != "" {
			return errors.New("commit sources must not use a tag")
		}
	case "flatpak":
		if !flatpakIDPattern.MatchString(source.App) {
			return errors.New("flatpak sources require source.app")
		}
		if source.Scope != "" && source.Scope != "user" {
			return errors.New("source.scope must be user")
		}
		if source.Remote != "" {
			if err := validateHTTPSURL("source.remote", source.Remote); err != nil {
				return err
			}
		}
		if source.Branch != "" && !flatpakBranchPattern.MatchString(source.Branch) {
			return errors.New("source.branch is invalid")
		}
	default:
		return fmt.Errorf("unsupported source.type %q", source.Type)
	}
	files := make(map[string]bool, len(source.Files))
	for index, file := range source.Files {
		if strings.TrimSpace(file.Name) == "" || filepath.Base(file.Name) != file.Name ||
			strings.Contains(file.Name, `\`) || file.Name == "." || files[file.Name] {
			return fmt.Errorf("source.files[%d].name is empty or duplicated", index)
		}
		files[file.Name] = true
		if err := validateHTTPSURL(fmt.Sprintf("source.files[%d].url", index), file.URL); err != nil {
			return err
		}
		if !hashPattern.MatchString(file.SHA256) {
			return fmt.Errorf("source.files[%d].sha256 must be a 64-character lowercase SHA-256", index)
		}
		if file.Size <= 0 {
			return fmt.Errorf("source.files[%d].size must be positive", index)
		}
	}
	return nil
}

func validateInstall(install Install, source Source) error {
	if install.Method != "wizard" && len(install.Run) > 0 {
		return errors.New("install.run is only supported for wizard installs")
	}
	switch install.Method {
	case "appimage", "archive", "script", "wizard":
		if install.File == "" && install.Method != "wizard" {
			return fmt.Errorf("install.file is required for %s installs", install.Method)
		}
		if install.File != "" && !hasSourceFile(source.Files, install.File) {
			return fmt.Errorf("install.file %q is not declared in source.files", install.File)
		}
		if install.Method == "archive" && len(install.Steps) == 0 {
			return errors.New("archive installs require at least one install step")
		}
		if install.Method == "appimage" {
			if !strings.HasPrefix(install.Target, "${HOME}/") || filepath.Clean(install.Target) == "${HOME}" {
				return errors.New("appimage installs require install.target under ${HOME}")
			}
			if strings.Contains(install.Target, `\`) {
				return errors.New("appimage install.target must use slash-separated paths")
			}
			for _, component := range strings.Split(strings.TrimPrefix(install.Target, "${HOME}/"), "/") {
				if component == "" || component == "." || component == ".." {
					return errors.New("appimage install.target must be a file path under ${HOME}")
				}
			}
		}
		if install.Method == "script" && len(install.Steps) == 0 {
			return errors.New("script installs require at least one install step")
		}
		if install.Method == "wizard" {
			if len(install.Run) == 0 {
				return errors.New("wizard installs require install.run")
			}
			if install.File == "" && len(install.Steps) == 0 {
				return errors.New("wizard installs require a pinned file or preparation steps")
			}
			if err := validateCommand(install.Run); err != nil {
				return fmt.Errorf("install.run: %w", err)
			}
		}
	case "flatpak":
		if !flatpakIDPattern.MatchString(install.App) {
			return errors.New("flatpak installs require a valid install.app")
		}
		if install.Scope != "" && install.Scope != "user" {
			return errors.New("install.scope must be user")
		}
		if !flatpakCommitPattern.MatchString(install.Commit) {
			return errors.New("flatpak installs require a full 64-character install.commit pin")
		}
		if install.Remote != "" && !flatpakNamePattern.MatchString(install.Remote) {
			return errors.New("install.remote is invalid")
		}
		if source.Remote != "" && install.Remote == "" {
			return errors.New("install.remote is required when source.remote is set")
		}
		if install.Branch != "" && !flatpakBranchPattern.MatchString(install.Branch) {
			return errors.New("install.branch is invalid")
		}
	default:
		return fmt.Errorf("unsupported install.method %q", install.Method)
	}
	if install.StripComponents < 0 {
		return errors.New("install.strip_components must not be negative")
	}
	if err := validateVariables(install.Target); err != nil {
		return fmt.Errorf("install.target: %w", err)
	}
	if install.Method == "flatpak" && source.Type != "flatpak" {
		return errors.New("flatpak installs require a flatpak source")
	}
	if source.Type == "flatpak" && install.Method != "flatpak" {
		return errors.New("flatpak sources require a flatpak install method")
	}
	for index, step := range install.Steps {
		if err := validateStep(step); err != nil {
			return fmt.Errorf("install.steps[%d]: %w", index, err)
		}
	}
	return nil
}

func validateActions(actions Actions) error {
	if actions.Uninstall != nil {
		if err := validateAction(*actions.Uninstall); err != nil {
			return fmt.Errorf("actions.uninstall: %w", err)
		}
	}
	if actions.Update != nil {
		if err := validateAction(*actions.Update); err != nil {
			return fmt.Errorf("actions.update: %w", err)
		}
	}
	for name, action := range map[string]*CommandAction{
		"launch": actions.Launch, "configure": actions.Configure,
	} {
		if action == nil {
			continue
		}
		modes := 0
		if len(action.Run) > 0 {
			modes++
		}
		if len(action.Steps) > 0 {
			modes++
		}
		if action.Manual != "" {
			modes++
		}
		if action.Unsupported {
			modes++
		}
		if modes != 1 {
			return fmt.Errorf("actions.%s must define exactly one of run, steps, manual, or unsupported", name)
		}
		if len(action.Run) > 0 {
			if err := validateCommand(action.Run); err != nil {
				return fmt.Errorf("actions.%s.run: %w", name, err)
			}
		}
		for index, step := range action.Steps {
			if err := validateStep(step); err != nil {
				return fmt.Errorf("actions.%s.steps[%d]: %w", name, index, err)
			}
		}
	}
	return nil
}

func validateAction(action Action) error {
	provided := 0
	if len(action.Steps) > 0 {
		provided++
	}
	if action.Manual != "" {
		provided++
	}
	if action.Unsupported {
		provided++
	}
	if provided != 1 {
		return errors.New("must define exactly one of steps, manual, or unsupported")
	}
	for index, step := range action.Steps {
		if err := validateStep(step); err != nil {
			return fmt.Errorf("steps[%d]: %w", index, err)
		}
	}
	return nil
}

func validateDetect(detect Detect) error {
	switch detect.Type {
	case "file":
		if detect.Path == "" {
			return errors.New("file detection requires detect.path")
		}
		if err := validateVariables(detect.Path); err != nil {
			return fmt.Errorf("detect.path: %w", err)
		}
	case "flatpak":
		if detect.App == "" {
			return errors.New("flatpak detection requires detect.app")
		}
	case "command":
		if err := validateCommand(detect.Run); err != nil {
			return fmt.Errorf("command detection: %w", err)
		}
	default:
		return fmt.Errorf("unsupported detect.type %q", detect.Type)
	}
	if detect.Version != nil {
		if err := validateCommand(detect.Version.Run); err != nil {
			return fmt.Errorf("detect.version.run: %w", err)
		}
		if strings.TrimSpace(detect.Version.Match) == "" {
			return errors.New("detect.version.match is required")
		}
		if _, err := regexp.Compile(detect.Version.Match); err != nil {
			return fmt.Errorf("invalid detect.version.match: %w", err)
		}
	}
	return nil
}

func validateStep(step Step) error {
	if err := validateCommand(step.Run); err != nil {
		return err
	}
	for _, value := range append(append([]string{}, step.Run...), step.CWD) {
		if err := validateVariables(value); err != nil {
			return err
		}
	}
	return nil
}

func validateCommand(command []string) error {
	if len(command) == 0 {
		return errors.New("run must be a non-empty argument list")
	}
	for _, arg := range command {
		if strings.TrimSpace(arg) == "" {
			return errors.New("run arguments must not be empty")
		}
		if err := validateVariables(arg); err != nil {
			return err
		}
	}
	return nil
}

func validateVariables(value string) error {
	cleaned := variablePattern.ReplaceAllStringFunc(value, func(match string) string {
		parts := variablePattern.FindStringSubmatch(match)
		if len(parts) > 1 && allowedVariables[parts[1]] {
			return ""
		}
		return match
	})
	for _, match := range variablePattern.FindAllStringSubmatch(value, -1) {
		if !allowedVariables[match[1]] {
			return fmt.Errorf("unsupported variable %q", match[1])
		}
	}
	if strings.Contains(cleaned, "${") {
		return fmt.Errorf("malformed variable in %q", value)
	}
	return nil
}

func validateReplacement(replacement Replacement, hasTakeover bool) error {
	if !offerIDPattern.MatchString(replacement.ID) {
		return fmt.Errorf("invalid offer id %q", replacement.ID)
	}
	if replacement.Date != "" {
		if _, err := time.Parse("2006-01-02", replacement.Date); err != nil {
			return errors.New("date must use YYYY-MM-DD")
		}
	}
	if hasTakeover && replacement.Takeover != "in_place" && replacement.Takeover != "reinstall" && replacement.Takeover != "manual" {
		return errors.New("takeover must be in_place, reinstall, or manual")
	}
	return nil
}

func validateHTTPSURL(field, value string) error {
	parsed, err := url.ParseRequestURI(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return fmt.Errorf("%s must be an absolute HTTPS URL", field)
	}
	return nil
}

func offerListsReplacement(replacements []Replacement, id string) bool {
	for _, replacement := range replacements {
		if replacement.ID == id {
			return true
		}
	}
	return false
}

func requiredText(field, value string, maxLength int) error {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxLength {
		return fmt.Errorf("%s must be non-empty and at most %d characters", field, maxLength)
	}
	return nil
}

func hasSourceFile(files []SourceFile, name string) bool {
	for _, file := range files {
		if file.Name == name {
			return true
		}
	}
	return false
}
