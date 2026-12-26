// Package exports implements native Go report export generation and authorized
// download (replacing Django export forwarding).
//
// Authorization is enforced BOTH at export creation and at download time,
// scoping rows to the requester's role, country boundary, and active filters.
// Every school-list export includes the authoritative Edify School ID.
package exports

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/aboutfile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	maxExportRows   = 50000
	maxRetainedJobs = 250
	jobRetentionTTL = 30 * time.Minute
)

var (
	ErrForbidden     = errors.New("exports: reader is not authorized for this export")
	ErrNotFound      = errors.New("exports: export job not found")
	ErrUnknownKind   = errors.New("exports: unsupported export kind")
	ErrUnknownFormat = errors.New("exports: unsupported export format")
)

type JobStatus string

const (
	StatusPending   JobStatus = "pending"
	StatusCompleted JobStatus = "completed"
	StatusFailed    JobStatus = "failed"
)

type Job struct {
	ID          string
	Kind        string
	Format      Format
	OwnerUserID string
	OwnerRole   string
	CountryID   string
	Filters     map[string]string
	Status      JobStatus
	RowCount    int
	SHA256      string
	Payload     []byte
	Error       string
	CreatedAt   time.Time
	CompletedAt *time.Time
}

type Manager struct {
	pool *pgxpool.Pool
	now  func() time.Time
	mu   sync.RWMutex
	jobs map[string]*Job
	// lists are the kinds, read from the database; a test gives its own.
	lists map[string]kind
}

func NewManager(pool *pgxpool.Pool, now func() time.Time) *Manager {
	if now == nil {
		now = time.Now
	}
	return &Manager{pool: pool, now: now, jobs: map[string]*Job{}, lists: kinds}
}

// Allowed is whether a person may run an export of this kind.
//
// A list leaves the platform only with a role whose rights include data
// export, as every page's own Export does; a person's own leave is theirs to
// keep whatever their role.
func Allowed(kind string, p auth.Principal) bool {
	return allowedRoles[kind][p.ActiveRole] && (kind == "leave_requests" || rbac.Grants(p.RoleKey(), "data.export"))
}

// Known is whether there is an export of this kind.
func Known(kind string) bool { return allowedRoles[kind] != nil }

var allowedRoles = map[string]map[string]bool{
	"country_map_schools": {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "CCEO": true, "ProjectCoordinator": true, "RegionalProgramLead": true, "RegionalVicePresident": true},
	"completed_visits":    {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "CCEO": true, "RegionalProgramLead": true, "RegionalVicePresident": true},
	"finance_weekly":      {"Admin": true, "CountryDirector": true, "Program Lead": true, "Accountant": true},
	"ssa_records":         {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "RegionalProgramLead": true, "RegionalVicePresident": true},
	"school_directory":    {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "CCEO": true, "ProjectCoordinator": true, "RegionalProgramLead": true, "RegionalVicePresident": true},
	"core_schools":        {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "CCEO": true, "RegionalProgramLead": true, "RegionalVicePresident": true},
	"clusters":            {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "CCEO": true, "RegionalProgramLead": true, "RegionalVicePresident": true},
	"cluster_schools":     {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "CCEO": true, "RegionalProgramLead": true, "RegionalVicePresident": true},
	"escalations":         {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "CCEO": true, "RegionalProgramLead": true, "RegionalVicePresident": true, "HumanResources": true},
	"leave_requests":      {"Admin": true, "CountryDirector": true, "Program Lead": true, "HumanResources": true, "CCEO": true, "ImpactAssessment": true, "Accountant": true},
	"debriefs":            {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "CCEO": true, "RegionalProgramLead": true},
	"decision_log":        {"Admin": true, "CountryDirector": true, "Program Lead": true, "ImpactAssessment": true, "RegionalProgramLead": true, "RegionalVicePresident": true},
}

// CreateAndRun validates authorization at creation time, generates the CSV
// payload directly from PostgreSQL scoped to the caller's country, and stores
// the immutable result with SHA-256 checksum.
func (m *Manager) CreateAndRun(ctx context.Context, p auth.Principal, kind string) (*Job, error) {
	return m.CreateAndRunFiltered(ctx, p, kind, nil)
}

// CreateAndRunFiltered generates a filtered CSV export authorized for p.
func (m *Manager) CreateAndRunFiltered(ctx context.Context, p auth.Principal, kind string, filters map[string]string) (*Job, error) {
	return m.CreateAndRunFormatted(ctx, p, kind, FormatCSV, filters)
}

// CreateAndRunFormatted generates a filtered export authorized for p in the
// requested format (csv, xlsx, or pdf).
func (m *Manager) CreateAndRunFormatted(ctx context.Context, p auth.Principal, kind string, format Format, filters map[string]string) (*Job, error) {
	if !Known(kind) {
		return nil, fmt.Errorf("%w: %s", ErrUnknownKind, kind)
	}
	if !Allowed(kind, p) {
		return nil, ErrForbidden
	}
	parsedFormat, ferr := ParseFormat(string(format))
	if ferr != nil {
		return nil, fmt.Errorf("%w: %s", ErrUnknownFormat, format)
	}
	countryID := ""
	if p.Country != nil {
		countryID = p.Country.ID
	}
	cleanFilters := make(map[string]string, len(filters))
	for k, v := range filters {
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if k != "" && v != "" && !strings.EqualFold(v, "all") {
			cleanFilters[k] = v
		}
	}
	ts := m.now().UTC()
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s:%s:%d", kind, parsedFormat, p.UserID, countryID, ts.UnixNano())))
	job := &Job{
		ID:          "exp_" + hex.EncodeToString(sum[:10]),
		Kind:        kind,
		Format:      parsedFormat,
		OwnerUserID: p.UserID,
		OwnerRole:   p.ActiveRole,
		CountryID:   countryID,
		Filters:     cleanFilters,
		Status:      StatusPending,
		CreatedAt:   ts,
	}
	m.mu.Lock()
	m.evictLocked(ts)
	m.jobs[job.ID] = job
	m.mu.Unlock()

	payload, count, err := m.generate(ctx, p, kind, parsedFormat, cleanFilters, ts)
	doneAt := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		job.Status = StatusFailed
		job.Error = err.Error()
		job.CompletedAt = &doneAt
		if refused(err) {
			err = ErrForbidden
		}
		return job, err
	}
	digest := sha256.Sum256(payload)
	job.Payload = payload
	job.RowCount = count
	job.SHA256 = hex.EncodeToString(digest[:])
	job.Status = StatusCompleted
	job.CompletedAt = &doneAt
	return job, nil
}

// evictLocked bounds memory usage under high export concurrency (export storms).
func (m *Manager) evictLocked(now time.Time) {
	for id, j := range m.jobs {
		if now.Sub(j.CreatedAt) > jobRetentionTTL {
			delete(m.jobs, id)
		}
	}
	if len(m.jobs) < maxRetainedJobs {
		return
	}
	type pair struct {
		id string
		at time.Time
	}
	all := make([]pair, 0, len(m.jobs))
	for id, j := range m.jobs {
		all = append(all, pair{id: id, at: j.CreatedAt})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
	toDrop := len(all) - maxRetainedJobs + 1
	for i := 0; i < toDrop && i < len(all); i++ {
		delete(m.jobs, all[i].id)
	}
}

// AuthorizeDownload re-verifies authorization and country boundary at download
// time so no unrelated user or cross-country principal can download another
// user's export artifact.
func (m *Manager) AuthorizeDownload(p auth.Principal, jobID string) (*Job, error) {
	m.mu.RLock()
	job, ok := m.jobs[jobID]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrNotFound
	}
	if p.ActiveRole != "Admin" {
		if job.OwnerUserID != p.UserID {
			return nil, ErrForbidden
		}
		readerCountry := ""
		if p.Country != nil {
			readerCountry = p.Country.ID
		}
		if job.CountryID != "" && readerCountry != "" && job.CountryID != readerCountry {
			return nil, ErrForbidden
		}
	}
	return job, nil
}

// generate reads the list and writes it in the format asked for.
func (m *Manager) generate(ctx context.Context, p auth.Principal, name string, format Format, filters map[string]string, at time.Time) ([]byte, int, error) {
	k, ok := m.lists[name]
	if !ok {
		return nil, 0, ErrUnknownKind
	}
	t, err := k.rows(ctx, reading{m: m, p: p, filters: filters})
	if err != nil {
		return nil, 0, err
	}
	query := url.Values{}
	for key, v := range filters {
		query.Set(key, v)
	}
	payload, err := write(k.title, format, aboutfile.About{Title: k.title, Query: query, By: p, At: at}, t)
	return payload, len(t.rows), err
}
