package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/SiluPanda/testguard/internal/config"
	"github.com/SiluPanda/testguard/internal/rules"
)

func sampleResult() *rules.CheckResult {
	return &rules.CheckResult{
		BaseRef:     "main",
		TargetLabel: "HEAD",
		DurationMs:  18,
		Passed:      false,
		Summary: rules.Summary{
			FilesChecked:     3,
			TestFilesChecked: 2,
			Errors:           1,
			Warnings:         1,
		},
		Findings: []rules.Finding{
			{
				RuleID:   config.RuleAssertionWeakened,
				Severity: config.SeverityError,
				File:     "tests/auth.test.ts",
				Line:     42,
				TestName: "Auth > validates token",
				Message:  `assertion weakened in "Auth > validates token" (toStrictEqual -> toBeTruthy)`,
				Before:   `expect(res).toStrictEqual({ ok: true })`,
				After:    `expect(res).toBeTruthy()`,
			},
			{
				RuleID:   config.RuleAssertionDropped,
				Severity: config.SeverityWarn,
				File:     "tests/api_test.go",
				Line:     15,
				TestName: "TestRateLimit",
				Message:  `assertions dropped in "TestRateLimit" (3 -> 1)`,
				Before:   `assert.Equal(t, 429, code)`,
				After:    `1 remaining assertions`,
			},
		},
	}
}

func TestWriteTextJSONAndSARIF(t *testing.T) {
	res := sampleResult()

	// Text format
	var textBuf bytes.Buffer
	if err := WriteText(&textBuf, res, Options{Version: "0.1.0", Color: false}); err != nil {
		t.Fatalf("WriteText failed: %v", err)
	}
	txt := textBuf.String()
	for _, want := range []string{"FAIL", "WARN", "tests/auth.test.ts:42", "[ASSERTION_WEAKENED]", "(18ms)"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text output missing %q:\n%s", want, txt)
		}
	}

	// JSON format
	var jsonBuf bytes.Buffer
	if err := WriteJSON(&jsonBuf, res, Options{Version: "0.1.0"}); err != nil {
		t.Fatalf("WriteJSON failed: %v", err)
	}
	var parsedJSON map[string]any
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsedJSON); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if parsedJSON["passed"] != false {
		t.Errorf("expected passed=false in JSON")
	}

	// SARIF v2.1.0 schema verification
	var sarifBuf bytes.Buffer
	if err := WriteSARIF(&sarifBuf, res, Options{Version: "0.1.0"}); err != nil {
		t.Fatalf("WriteSARIF failed: %v", err)
	}
	var sarif struct {
		Schema  string `json:"$schema"`
		Version string `json:"version"`
		Runs    []struct {
			Tool struct {
				Driver struct {
					Name           string `json:"name"`
					Version        string `json:"version"`
					InformationURI string `json:"informationUri"`
					Rules          []struct {
						ID string `json:"id"`
					} `json:"rules"`
				} `json:"driver"`
			} `json:"tool"`
			Results []struct {
				RuleID    string `json:"ruleId"`
				Level     string `json:"level"`
				Message   struct{ Text string `json:"text"` } `json:"message"`
				Locations []struct {
					PhysicalLocation struct {
						ArtifactLocation struct{ URI string `json:"uri"` } `json:"artifactLocation"`
						Region           struct{ StartLine int `json:"startLine"` } `json:"region"`
					} `json:"physicalLocation"`
				} `json:"locations"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(sarifBuf.Bytes(), &sarif); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if sarif.Version != "2.1.0" || !strings.Contains(sarif.Schema, "sarif-2.1.0") {
		t.Fatalf("unexpected SARIF header: version=%q schema=%q", sarif.Version, sarif.Schema)
	}
	if len(sarif.Runs) != 1 || sarif.Runs[0].Tool.Driver.Name != "testguard" {
		t.Fatalf("unexpected SARIF runs: %+v", sarif.Runs)
	}
	if len(sarif.Runs[0].Tool.Driver.Rules) != 6 {
		t.Fatalf("expected 6 SARIF rules, got %d", len(sarif.Runs[0].Tool.Driver.Rules))
	}
	if len(sarif.Runs[0].Results) != 2 {
		t.Fatalf("expected 2 SARIF results, got %d", len(sarif.Runs[0].Results))
	}
	r0 := sarif.Runs[0].Results[0]
	if r0.RuleID != config.RuleAssertionWeakened || r0.Level != "error" || r0.Locations[0].PhysicalLocation.Region.StartLine != 42 {
		t.Errorf("unexpected SARIF result[0]: %+v", r0)
	}
	r1 := sarif.Runs[0].Results[1]
	if r1.RuleID != config.RuleAssertionDropped || r1.Level != "warning" {
		t.Errorf("unexpected SARIF result[1]: %+v", r1)
	}
}
