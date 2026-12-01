package reportreview

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	contract "github.com/abietic/argus/pkg/contracts/v1alpha1"
)

const maxMigrationChecks = 200

var (
	migrationCheckID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)
	markdownFence    = regexp.MustCompile("^(?: {0,3})(`{3,}|~{3,})(.*)$")
)

type migrationCheck struct {
	expected string
	observed string
	line     int
}

func auditAPIMigration(inputs map[string][]byte) ([]contract.ReportFinding, error) {
	var facts struct {
		SchemaVersion string `json:"schema_version"`
		ChangeRef     string `json:"change_ref"`
		ChecksSHA256  string `json:"checks_sha256"`
		CheckCount    int    `json:"check_count"`
	}
	rawFacts := inputs["facts.json"]
	approvedCSV := inputs["checks.csv"]
	decoder := json.NewDecoder(bytes.NewReader(rawFacts))
	decoder.DisallowUnknownFields()
	if !utf8.Valid(rawFacts) || decoder.Decode(&facts) != nil || decoder.Decode(new(any)) != io.EOF ||
		facts.SchemaVersion != "api-migration-checks.facts.v1" || !migrationCheckID.MatchString(facts.ChangeRef) ||
		facts.ChecksSHA256 != digest(approvedCSV) || facts.CheckCount < 1 || facts.CheckCount > maxMigrationChecks {
		return nil, fmt.Errorf("invalid API migration facts or approved checks digest")
	}
	approved, err := readMigrationChecks(string(approvedCSV))
	if err != nil || len(approved) != facts.CheckCount {
		return nil, fmt.Errorf("approved API migration checks contradict the frozen facts")
	}
	table, start, err := migrationReportTable(string(inputs[reportName]))
	if err != nil {
		return []contract.ReportFinding{{Code: "checks-table-invalid", Summary: err.Error()}}, nil
	}
	reported, err := readMigrationChecks(table)
	if err != nil {
		return []contract.ReportFinding{{Code: "checks-table-invalid", Summary: err.Error(), Line: uint64(start + 1)}}, nil
	}

	var missing, mismatch, extra []string
	for id, want := range approved {
		got, exists := reported[id]
		switch {
		case !exists:
			missing = append(missing, id)
		case got.expected != want.expected || got.observed != want.observed:
			mismatch = append(mismatch, id)
		}
	}
	for id := range reported {
		if _, exists := approved[id]; !exists {
			extra = append(extra, id)
		}
	}
	findings := make([]contract.ReportFinding, 0, 3)
	for _, group := range []struct {
		ids     []string
		code    string
		summary string
	}{
		{missing, "check-missing", "Missing approved migration check"},
		{mismatch, "check-value-mismatch", "Migration check differs from the approved expected or observed value"},
		{extra, "check-unapproved", "Unexpected migration check outside the approved evidence"},
	} {
		if len(group.ids) == 0 {
			continue
		}
		slices.Sort(group.ids)
		id := group.ids[0]
		finding := contract.ReportFinding{Code: group.code, Summary: fmt.Sprintf("%s %s (%d in total).", group.summary, id, len(group.ids))}
		if row, exists := reported[id]; exists {
			finding.Line = uint64(start + row.line)
		}
		findings = append(findings, finding)
	}
	return findings, nil
}

func readMigrationChecks(text string) (map[string]migrationCheck, error) {
	if !utf8.ValidString(text) {
		return nil, errors.New("Migration checks must be UTF-8 CSV.")
	}
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\uFEFF")))
	reader.FieldsPerRecord = 3
	header, err := reader.Read()
	if err != nil || !slices.Equal(header, []string{"check_id", "expected", "observed"}) {
		return nil, errors.New("Use the CSV header check_id,expected,observed.")
	}
	rows := make(map[string]migrationCheck)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil || len(rows) == maxMigrationChecks || !migrationCheckID.MatchString(record[0]) ||
			strings.TrimSpace(record[1]) == "" || strings.TrimSpace(record[2]) == "" {
			return nil, errors.New("Use up to 200 valid, nonempty migration check records.")
		}
		if _, exists := rows[record[0]]; exists {
			return nil, errors.New("Migration check IDs must be unique.")
		}
		line, _ := reader.FieldPos(0)
		rows[record[0]] = migrationCheck{expected: record[1], observed: record[2], line: line}
	}
}

func migrationReportTable(report string) (string, int, error) {
	lines := strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n")
	var fence string
	var name string
	var start, tableStart int
	var table string
	for index, line := range lines {
		match := markdownFence.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		if fence == "" {
			fence, name, start = match[1], strings.TrimSpace(match[2]), index+1
			continue
		}
		if match[1][0] != fence[0] || len(match[1]) < len(fence) || strings.TrimSpace(match[2]) != "" {
			continue
		}
		if name == "csv" {
			if tableStart != 0 {
				return "", 0, errors.New("Use one fenced CSV block for the migration checks.")
			}
			table, tableStart = strings.Join(lines[start:index], "\n"), start
		}
		fence = ""
	}
	if tableStart == 0 || fence != "" && name == "csv" {
		return "", 0, errors.New("Include one complete fenced CSV block for the migration checks.")
	}
	return table, tableStart, nil
}
