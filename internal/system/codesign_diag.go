package system

import "strings"

// CodeSignDiag is parsed `codesign -dvvv` + `codesign -d -r-`
// output for diagnostics. Ad-hoc signing is not a stable TCC
// identity; showing identifier/signature/CDHash/DR type makes
// re-approval after update explainable instead of mysterious.
type CodeSignDiag struct {
	Identifier            string
	Signature             string
	TeamIdentifier        string
	CDHash                string
	DesignatedRequirement string // cdhash | identifier-only | anchor | unknown
}

func ParseCodeSignDiag(dvOutput, reqOutput string) CodeSignDiag {
	var d CodeSignDiag
	for _, line := range strings.Split(dvOutput, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Identifier="):
			d.Identifier = strings.TrimPrefix(line, "Identifier=")
		case strings.HasPrefix(line, "Signature="):
			d.Signature = strings.TrimPrefix(line, "Signature=")
		case strings.HasPrefix(line, "TeamIdentifier="):
			d.TeamIdentifier = strings.TrimPrefix(line, "TeamIdentifier=")
		case strings.HasPrefix(line, "CDHash="):
			d.CDHash = strings.TrimPrefix(line, "CDHash=")
		case strings.HasPrefix(line, "Authority=Developer ID"):
			if d.Signature == "" {
				d.Signature = "developer-id"
			}
		}
	}
	r := reqOutput
	switch {
	case strings.Contains(r, "cdhash"):
		d.DesignatedRequirement = "cdhash"
	case strings.Contains(r, "anchor apple"):
		d.DesignatedRequirement = "anchor"
	case strings.Contains(r, "identifier"):
		// Identifier with no cdhash/anchor: weakened DR.
		d.DesignatedRequirement = "identifier-only"
	default:
		d.DesignatedRequirement = "unknown"
	}
	return d
}
