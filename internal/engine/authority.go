package engine

import "strings"

// AuthorityInfo encodes normalized authority rank and weight for a document status.
type AuthorityInfo struct {
	Tier         int     `json:"tier"`
	Label        string  `json:"label"`
	Weight       float64 `json:"weight"`
	IsDeprecated bool    `json:"is_deprecated"`
}

// ClassifyStatus maps common spec/canon/ADR status values into normalized authority tiers.
func ClassifyStatus(status string, hasSupersededBy bool) AuthorityInfo {
	if hasSupersededBy {
		return AuthorityInfo{Tier: 0, Label: "superseded", Weight: 0.15, IsDeprecated: true}
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "canonical", "final", "living", "accepted", "active", "implemented", "ratified":
		return AuthorityInfo{Tier: 5, Label: "authoritative", Weight: 1.65}
	case "last call", "review", "wip", "proposed", "provisional":
		return AuthorityInfo{Tier: 4, Label: "review", Weight: 1.20}
	case "":
		return AuthorityInfo{Tier: 3, Label: "unclassified", Weight: 1.00}
	case "draft", "idea", "experimental":
		return AuthorityInfo{Tier: 2, Label: "draft", Weight: 0.72}
	case "stagnant", "deferred", "postponed", "moved":
		return AuthorityInfo{Tier: 1, Label: "stagnant", Weight: 0.40}
	case "withdrawn", "deprecated", "superseded", "rejected", "obsolete", "archived":
		return AuthorityInfo{Tier: 0, Label: "deprecated", Weight: 0.15, IsDeprecated: true}
	default:
		return AuthorityInfo{Tier: 3, Label: "other", Weight: 0.95}
	}
}
