package projectcapacity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The EdTech programs (internal/edtech) are projects a school joins only once
// the Project Coordinator accepts it, within each person's places for the
// year. Every other way of adding a school sends people to their own form.

func programForm(project string) string {
	return project + " is an EdTech program, so the Project Coordinator accepts each school first. Use Add to EdTech Program instead."
}

// IsProgram is whether the project is an EdTech program.
func (s *Service) IsProgram(ctx context.Context, projectID string) (bool, error) {
	var is bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM project pr WHERE pr.id = $1 AND `+schooldirectory.EdTechProgram+`)`, projectID).Scan(&is)
	if err != nil {
		return false, fmt.Errorf("projectcapacity: reading whether the project is an EdTech program: %w", err)
	}
	return is, nil
}

// ProgramRefusal is why a program cannot take a school, whoever asks, or
// empty: whose schools a person may add is the program's own question.
func (s *Service) ProgramRefusal(ctx context.Context, projectID, schoolPK string) (string, error) {
	pr, sc, err := s.enrolling(ctx, projectID, schoolPK)
	if err != nil {
		return "", err
	}
	if !slices.Contains(rules.OpenStatuses, pr.status) {
		return pr.name + " is " + strings.ToLower(statusLabel(pr.status)) + ", so it takes no new school.", nil
	}
	return s.enrolRefusal(ctx, auth.Principal{}, pr, sc, false)
}

func (s *Service) enrolling(ctx context.Context, projectID, schoolPK string) (enrolProject, enrolSchool, error) {
	pr, err := s.readEnrolProject(ctx, projectID)
	if err != nil {
		return pr, enrolSchool{}, fmt.Errorf("projectcapacity: reading the project: %w", err)
	}
	sc, err := s.readEnrolSchool(ctx, schoolPK)
	return pr, sc, err
}

// EnrolIn puts an accepted school in its program, in the save's own
// transaction; by is the account that added it and holder whose place it
// uses. The answer is why it could not join, or empty.
func (s *Service) EnrolIn(ctx context.Context, tx pgx.Tx, projectID, schoolPK, holder, by, notes string) (string, error) {
	pr, sc, err := s.enrolling(ctx, projectID, schoolPK)
	if err != nil {
		return "", err
	}
	answer, err := s.enrolIn(ctx, tx, by, pr, sc, holder, EnrolForm{Notes: notes})
	return answer.Error, err
}

// Officers are the staff each school is with, by its record id: those
// assigned to it and its account owner.
func (s *Service) Officers(ctx context.Context, schools []string) (map[string][]string, error) {
	rows, err := s.db.Query(ctx, `SELECT school_id, staff_id FROM staff_school_assignment WHERE school_id = ANY($1)
UNION SELECT id, account_owner_id FROM school WHERE id = ANY($1) AND account_owner_id IS NOT NULL ORDER BY 1, 2`, schools)
	if err != nil {
		return nil, fmt.Errorf("projectcapacity: reading the schools' officers: %w", err)
	}
	out := map[string][]string{}
	var school, staff string
	if _, err := pgx.ForEachRow(rows, []any{&school, &staff}, func() error { out[school] = append(out[school], staff); return nil }); err != nil {
		return nil, errors.Join(errors.New("projectcapacity: reading a school's officer"), err)
	}
	return out, nil
}
