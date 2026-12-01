package reportreview

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/abietic/argus/internal/store/local"
	contract "github.com/abietic/argus/pkg/contracts/v1alpha1"
)

func TestAPIMigrationReviewReworkAndReplay(t *testing.T) {
	approved := []byte("check_id,expected,observed\nstatus-code,200,200\nhealth-schema,v2,v2\npagination-cursor,present,present\n")
	facts := []byte(fmt.Sprintf(`{"schema_version":"api-migration-checks.facts.v1","change_ref":"demo","checks_sha256":%q,"check_count":3}`, digest(approved)))
	store, err := local.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, report, verdict string
		findings              int
	}{
		{"initial", "# Checks\n~~~csv\ncheck_id,expected,observed\nstatus-code,200,200\nhealth-schema,v2,v1\n~~~\n", contract.ReportReviewNeedsRework, 2},
		{"revised", "# Checks\n~~~csv\n" + string(approved) + "~~~\n", contract.ReportReviewPassed, 0},
		{"duplicate", "~~~csv\n" + string(approved) + "status-code,200,200\n~~~\n", contract.ReportReviewNeedsRework, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range map[string][]byte{"report.md": []byte(tc.report), "facts.json": facts, "checks.csv": approved} {
				if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			request := contract.ReportReviewRequest{
				SchemaVersion: contract.ReportReviewRequestSchema, IdempotencyKey: tc.name, TaskID: "task-1", TaskRevision: 4,
				WorkerRunID: "worker-1", ArtifactID: "report-" + tc.name, ArtifactSHA256: digest([]byte(tc.report)),
				Profile: contract.APIMigrationChecksProfile, EvidenceSHA256: map[string]string{"facts.json": digest(facts), "checks.csv": digest(approved)},
			}
			raw, err := Run(t.Context(), store, request, dir)
			if err != nil {
				t.Fatal(err)
			}
			result, err := contract.DecodeReportReviewResult(raw)
			if err != nil || result.Verdict != tc.verdict || len(result.Findings) != tc.findings {
				t.Fatalf("result = %+v, error = %v", result, err)
			}
			switch tc.name {
			case "initial":
				if result.Findings[0].Code != "check-missing" || result.Findings[1].Code != "check-value-mismatch" || result.Findings[1].Line != 5 {
					t.Fatalf("unexpected findings: %+v", result.Findings)
				}
			case "duplicate":
				if result.Findings[0].Code != "checks-table-invalid" {
					t.Fatalf("unexpected findings: %+v", result.Findings)
				}
			}
			replay, err := Run(t.Context(), store, request, filepath.Join(dir, "absent"))
			if err != nil || !bytes.Equal(raw, replay) {
				t.Fatalf("terminal replay did not preserve bytes: %v", err)
			}
			request.EvidenceSHA256["configured-costs.csv"] = request.EvidenceSHA256["checks.csv"]
			delete(request.EvidenceSHA256, "checks.csv")
			if _, err := Run(t.Context(), store, request, dir); err == nil {
				t.Fatal("accepted evidence for a different profile")
			}
		})
	}
}
