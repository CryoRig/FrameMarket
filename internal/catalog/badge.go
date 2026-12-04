package catalog

import "sort"

// Badge is the compatibility summary shown for an offer on a specific SteamOS version.
type Badge struct {
	Status  string `json:"status"`
	Label   string `json:"label"`
	Hint    string `json:"hint,omitempty"`
	Blocked bool   `json:"blocked"`
}

// CompatibilityBadge picks the newest report for the offer's version on steamOS.
// Without one the offer is "untested" (installable) with the newest other report as a hint;
// only a known "broken" report for exactly this combination blocks installation.
func CompatibilityBadge(offer Offer, compatibility Compatibility, steamOS string) Badge {
	var exact, sameVersion, anyReport *CompatibilityReport
	for index := range compatibility.Reports {
		report := &compatibility.Reports[index]
		if report.Version == offer.Version && steamOS != "" && report.SteamOS == steamOS {
			exact = newerReport(exact, report)
		}
		if report.Version == offer.Version {
			sameVersion = newerReport(sameVersion, report)
		}
		anyReport = newerReport(anyReport, report)
	}

	osLabel := "SteamOS " + steamOS
	if steamOS == "" {
		osLabel = "this SteamOS version"
	}
	if exact != nil {
		badge := Badge{Status: exact.Status, Hint: exact.Notes}
		switch exact.Status {
		case "tested":
			badge.Label = "Tested on " + osLabel
		case "caveats":
			badge.Label = "Works with caveats on " + osLabel
		case "broken":
			badge.Label = "Known broken on " + osLabel
			badge.Blocked = true
		}
		return badge
	}

	badge := Badge{Status: "untested", Label: "Untested on " + osLabel}
	if hint := sameVersion; hint != nil {
		badge.Hint = "Last report: " + hint.Status + " on SteamOS " + hint.SteamOS + " (" + hint.Date + ")"
	} else if hint := anyReport; hint != nil {
		badge.Hint = "Last report: version " + hint.Version + " " + hint.Status + " on SteamOS " + hint.SteamOS + " (" + hint.Date + ")"
	}
	return badge
}

func newerReport(current, candidate *CompatibilityReport) *CompatibilityReport {
	// Dates are YYYY-MM-DD, so string order is date order; later entries win ties.
	if current == nil || candidate.Date >= current.Date {
		return candidate
	}
	return current
}

// Conflicts returns the offers known to be incompatible with id, in either direction.
func (c Catalog) Conflicts(id string) []Incompatibility {
	var conflicts []Incompatibility
	seen := map[string]bool{}
	for _, incompatibility := range c.Compatibility[id].IncompatibleWith {
		if !seen[incompatibility.ID] {
			seen[incompatibility.ID] = true
			conflicts = append(conflicts, incompatibility)
		}
	}
	for otherID, compatibility := range c.Compatibility {
		if otherID == id || seen[otherID] {
			continue
		}
		for _, incompatibility := range compatibility.IncompatibleWith {
			if incompatibility.ID == id {
				seen[otherID] = true
				conflicts = append(conflicts, Incompatibility{ID: otherID, Reason: incompatibility.Reason, Report: incompatibility.Report})
				break
			}
		}
	}
	sort.Slice(conflicts, func(i, j int) bool { return conflicts[i].ID < conflicts[j].ID })
	return conflicts
}
