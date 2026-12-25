package report

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"

	"github.com/SiluPanda/testguard/internal/config"
	"github.com/SiluPanda/testguard/internal/rules"
)

const (
	sarifSchema  = "https://json.schemastore.org/sarif-2.1.0.json"
	sarifVersion = "2.1.0"
	infoURI      = "https://github.com/SiluPanda/testguard"
)

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string                   `json:"name"`
	Version        string                   `json:"version"`
	InformationURI string                   `json:"informationUri"`
	Rules          []sarifReportingRuleDesc `json:"rules"`
}

type sarifReportingRuleDesc struct {
	ID                   string                   `json:"id"`
	Name                 string                   `json:"name"`
	ShortDescription     sarifMessage             `json:"shortDescription"`
	FullDescription      sarifMessage             `json:"fullDescription"`
	DefaultConfiguration sarifRuleConfig          `json:"defaultConfiguration"`
	Properties           sarifReportingProperties `json:"properties"`
}

type sarifRuleConfig struct {
	Level string `json:"level"`
}

type sarifReportingProperties struct {
	Tags []string `json:"tags"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"`
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           sarifRegion           `json:"region"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
}

// WriteSARIF writes a GitHub Code Scanning compatible SARIF v2.1.0 report.
func WriteSARIF(w io.Writer, res *rules.CheckResult, opts Options) error {
	catalog := rules.Catalog()
	sarifRules := make([]sarifReportingRuleDesc, 0, len(catalog))
	for _, meta := range catalog {
		sarifRules = append(sarifRules, sarifReportingRuleDesc{
			ID:               meta.ID,
			Name:             meta.Name,
			ShortDescription: sarifMessage{Text: meta.ShortDescription},
			FullDescription:  sarifMessage{Text: meta.FullDescription},
			DefaultConfiguration: sarifRuleConfig{
				Level: sarifLevel(meta.DefaultSeverity),
			},
			Properties: sarifReportingProperties{
				Tags: meta.Tags,
			},
		})
	}

	sarifResults := make([]sarifResult, 0, len(res.Findings))
	for _, f := range res.Findings {
		msg := f.Message
		if f.Before != "" && f.After != "" {
			msg = fmt.Sprintf("%s (before: %s | after: %s)", f.Message, f.Before, f.After)
		}
		line := f.Line
		if line < 1 {
			line = 1
		}
		sarifResults = append(sarifResults, sarifResult{
			RuleID:  f.RuleID,
			Level:   sarifLevel(f.Severity),
			Message: sarifMessage{Text: msg},
			Locations: []sarifLocation{
				{
					PhysicalLocation: sarifPhysicalLocation{
						ArtifactLocation: sarifArtifactLocation{
							URI: filepath.ToSlash(f.File),
						},
						Region: sarifRegion{
							StartLine: line,
						},
					},
				},
			},
		})
	}

	ver := opts.Version
	if ver == "" {
		ver = "0.2.0"
	}

	log := sarifLog{
		Schema:  sarifSchema,
		Version: sarifVersion,
		Runs: []sarifRun{
			{
				Tool: sarifTool{
					Driver: sarifDriver{
						Name:           "testguard",
						Version:        ver,
						InformationURI: infoURI,
						Rules:          sarifRules,
					},
				},
				Results: sarifResults,
			},
		},
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(log)
}

func sarifLevel(sev config.Severity) string {
	switch sev {
	case config.SeverityError:
		return "error"
	case config.SeverityWarn:
		return "warning"
	default:
		return "note"
	}
}
