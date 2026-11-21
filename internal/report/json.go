package report

import (
	"encoding/json"
	"io"

	"github.com/SiluPanda/testguard/internal/mutate"
	"github.com/SiluPanda/testguard/internal/rules"
)

type jsonPayload struct {
	Version     string                  `json:"version"`
	Base        string                  `json:"base"`
	Target      string                  `json:"target"`
	DurationMs  int64                   `json:"duration_ms"`
	Passed      bool                    `json:"passed"`
	Summary     rules.Summary           `json:"summary"`
	Languages   []string                `json:"languages,omitempty"`
	Findings    []rules.Finding         `json:"findings"`
	Allowed     []rules.AllowedOverride `json:"allowed,omitempty"`
	Mutations   []mutate.Result         `json:"mutations,omitempty"`
}

// WriteJSON emits structured JSON output.
func WriteJSON(w io.Writer, res *rules.CheckResult, opts Options) error {
	passed := res.Passed && !anyMutationFailed(opts.Mutations)
	findings := res.Findings
	if findings == nil {
		findings = []rules.Finding{}
	}
	payload := jsonPayload{
		Version:    opts.Version,
		Base:       res.BaseRef,
		Target:     res.TargetLabel,
		DurationMs: res.DurationMs,
		Passed:     passed,
		Summary:    res.Summary,
		Languages:  res.Languages,
		Findings:   findings,
		Allowed:    res.Allowed,
		Mutations:  opts.Mutations,
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}
