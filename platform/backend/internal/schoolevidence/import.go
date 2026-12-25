package schoolevidence

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// importMax is MAX_CSV_ROWS.
const importMax = 2000

var importNeeds = []string{"school_id", "assessment_type", "assessed_on", "grade_level", "subject", "learners_tested"}

// Import is upload_learning_csv: every row of a learning results file is
// recorded in tx, or none of them and the rows to fix are listed.
func (e Evidence) Import(ctx context.Context, tx pgx.Tx, p auth.Principal, fileName string, raw []byte) (int, []string, error) {
	if !mayRecord(p) {
		return 0, nil, refuse(notRecorder)
	}
	rows, err := readResults(raw)
	if err != nil {
		return 0, nil, err
	}
	codes := []string{}
	for _, r := range rows {
		if code := r["school_id"]; code != "" && !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	schools, err := e.schoolsByCode(ctx, tx, p, codes)
	if err != nil {
		return 0, nil, err
	}
	type entry struct {
		number int
		school school
		fields *fields
		row    form
	}
	var parsed []entry
	var faults []string
	seen := map[string]bool{}
	for i, r := range rows {
		number := i + 2
		for _, kind := range rules.AssessmentTypes {
			if strings.EqualFold(kind[1], r["assessment_type"]) {
				r["assessment_type"] = kind[0]
			}
		}
		s, known := schools[r["school_id"]]
		if !known {
			code := r["school_id"]
			if code == "" {
				code = "(blank)"
			}
			faults = append(faults, fmt.Sprintf("Row %d: No school with ID %s is in your country.", number, code))
			continue
		}
		fs, err := e.learningFields(r)
		var no *Refusal
		if errors.As(err, &no) {
			faults = append(faults, fmt.Sprintf("Row %d: %s", number, no.Message))
			continue
		}
		if err != nil {
			return 0, nil, err
		}
		key := strings.Join([]string{s.id, r["assessment_type"], fs.dated.Format(time.DateOnly),
			strings.ToLower(r.raw("grade_level")), strings.ToLower(r.raw("subject"))}, "\x00")
		if seen[key] {
			faults = append(faults, fmt.Sprintf("Row %d: The same result appears twice in this file.", number))
			continue
		}
		seen[key] = true
		parsed = append(parsed, entry{number, s, fs, r})
	}
	if len(faults) == 0 {
		for _, x := range parsed {
			dup, err := duplicateLearning(ctx, tx, x.school.id, x.fields, "")
			if err != nil {
				return 0, nil, err
			}
			if dup {
				faults = append(faults, fmt.Sprintf("Row %d: %s already has this result recorded.", x.number, x.school.name))
			}
		}
	}
	if len(faults) > 0 {
		return 0, faults, nil
	}
	now := e.now()
	used := []string{}
	for _, x := range parsed {
		if code := x.row["school_id"]; !slices.Contains(used, code) {
			used = append(used, code)
		}
		cols := append([]string{"id", "created_at", "updated_at", "source", "environment", "country", "fy", "evidence_reference", "notes",
			"recorded_by_user_id", "verification_status", "return_reason", "school_id"}, x.fields.cols...)
		vals := append([]any{cuid.New(), now, now, "manual_upload", "production", x.school.country, operationalFY(x.fields.dated),
			first(x.row["evidence_reference"], referenceMax), first(x.row["notes"], notesMax), p.UserID, pending, "", x.school.id}, x.fields.values...)
		if _, err := tx.Exec(ctx, insertSQL(kinds[learning].table, cols), vals...); err != nil {
			return 0, nil, fmt.Errorf("schoolevidence: recording a row of the file: %w", err)
		}
	}
	slices.Sort(used)
	listed := make([]any, len(used)) // the audit chain hashes plain lists
	for i, code := range used {
		listed[i] = code
	}
	_, err = audit.Append(ctx, tx, audit.Entry{Action: "ia.school_evidence.learning_csv_uploaded", SubjectKind: audit.Text(kinds[learning].model),
		ActorID: audit.Text(p.UserID), ActorRole: audit.Text(p.ActiveRole), Success: true,
		Payload: map[string]any{"rows": len(parsed), "file_name": fileName, "school_ids": listed}}, now)
	if err != nil {
		return 0, nil, fmt.Errorf("schoolevidence: auditing the file: %w", err)
	}
	return len(parsed), nil, nil
}

func first(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// readResults is the file's rows by their lower-cased headings.
func readResults(raw []byte) ([]form, error) {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(raw) {
		return nil, refuse("The file must be a UTF-8 CSV.")
	}
	reader := csv.NewReader(bytes.NewReader(raw))
	reader.FieldsPerRecord, reader.LazyQuotes = -1, true
	lines, err := reader.ReadAll()
	if err != nil {
		return nil, refuse("The file could not be read as a CSV.")
	}
	heads := []string{}
	if len(lines) > 0 {
		for _, h := range lines[0] {
			heads = append(heads, strings.ToLower(strings.TrimSpace(h)))
		}
		lines = lines[1:]
	}
	absent := slices.DeleteFunc(slices.Clone(importNeeds), func(c string) bool { return slices.Contains(heads, c) })
	switch {
	case len(absent) > 0:
		return nil, refuse("The file is missing the column(s): " + strings.Join(absent, ", ") + ".")
	case len(lines) == 0:
		return nil, refuse("The file has no result rows.")
	case len(lines) > importMax:
		return nil, refuse(fmt.Sprintf("Upload at most %d rows at a time.", importMax))
	}
	out := make([]form, len(lines))
	for i, line := range lines {
		out[i] = form{}
		for j, h := range heads {
			out[i][h] = ""
			if j < len(line) {
				out[i][h] = strings.TrimSpace(line[j])
			}
		}
	}
	return out, nil
}

// schoolsByCode are the schools of the reader's scope with those IDs.
func (e Evidence) schoolsByCode(ctx context.Context, tx pgx.Tx, p auth.Principal, codes []string) (map[string]school, error) {
	var args []any
	where, err := e.reach(ctx, p, &args)
	if err != nil {
		return nil, err
	}
	args = append(args, codes)
	rows, err := tx.Query(ctx, `SELECT s.school_id, s.id, s.name, COALESCE(TRIM(g.country), '') FROM school s LEFT JOIN region g ON g.id = s.region_id
WHERE `+where+fmt.Sprintf(` AND s.school_id = ANY($%d)`, len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("schoolevidence: reading the file's schools: %w", err)
	}
	defer rows.Close()
	out := map[string]school{}
	for rows.Next() {
		var code string
		var s school
		if err := rows.Scan(&code, &s.id, &s.name, &s.country); err != nil {
			return nil, fmt.Errorf("schoolevidence: reading the file's schools: %w", err)
		}
		out[code] = s
	}
	return out, rows.Err()
}
