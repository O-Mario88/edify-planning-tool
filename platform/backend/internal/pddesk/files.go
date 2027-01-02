package pddesk

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/formpdf"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationjobs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// formFile is a request's completed form.
var formFile = regexp.MustCompile(`^` + form + `/([^/]+)/form\.pdf$`)

var filePath = regexp.MustCompile(`^` + page + `/(evidence|certificate)/([^/]+?)(/pdf)?$`)

type fileRead = func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error)

// FileRoute answers a request's attachments and certificates
// (pd_evidence_file_view, pd_certificate_file_view): the employee's, their
// supervisor's, HR's and the leadership's to open.
func FileRoute(db desk.Querier, files desk.Files) func(string) (fileRead, bool) {
	return func(target string) (fileRead, bool) {
		if m := formFile.FindStringSubmatch(target); m != nil {
			return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
				name, body, err := printed(&desk.Call{Context: ctx, Person: p, Path: target, Now: time.Now().UTC(), Zone: homecountry.Zone(), Q: db}, m[1])
				return name, body, true, err
			}, true
		}
		m := filePath.FindStringSubmatch(target)
		if m == nil {
			return nil, false
		}
		sql := `SELECT f.uri, f.original_name, r.staff_id FROM pd_evidence f JOIN pd_request r ON r.id = f.request_id WHERE f.id = $1`
		if m[1] == "certificate" {
			sql = `SELECT f.uri, f.original_name, r.staff_id FROM pd_certificate f JOIN pd_request r ON r.id = f.request_id WHERE f.id = $1`
		}
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			var stored, name, staff string
			err := db.QueryRow(ctx, sql, m[2]).Scan(&stored, &name, &staff)
			if errors.Is(err, pgx.ErrNoRows) {
				return "", nil, true, pagegate.ErrNotAvailable
			}
			if err != nil {
				return "", nil, true, fmt.Errorf("pddesk: reading a file's record: %w", err)
			}
			if may, err := opensFiles(ctx, db, p, staff); err != nil || !may {
				return "", nil, true, errors.Join(err, notOpen(may))
			}
			body, err := files.Get(ctx, namespace, stored)
			if err != nil {
				return "", nil, true, fmt.Errorf("pddesk: reading a file: %w", err)
			}
			if m[3] != "" && !bytes.HasPrefix(body, []byte("%PDF")) {
				// A photographed certificate, on a page of its own.
				if body, _, err = formpdf.Merge([]formpdf.Source{{Name: name, Body: body}}, 1); err != nil {
					return "", nil, true, fmt.Errorf("pddesk: putting a photo on a page: %w", err)
				}
				name = strings.TrimSuffix(name, path.Ext(name)) + ".pdf"
			}
			return name, body, true, nil
		}, true
	}
}

func notOpen(may bool) error {
	if may {
		return nil
	}
	return pagegate.ErrNotAvailable
}

// opensFiles is _authorized_for_pd_file.
func opensFiles(ctx context.Context, db schooldirectory.Querier, p auth.Principal, staff string) (bool, error) {
	if (p.StaffProfileID != "" && staff == p.StaffProfileID) || desk.Among(p.ActiveRole, hr, director, regional, admin) {
		return true, nil
	}
	_, boss, err := notificationjobs.PDSupervisorOf(ctx, db, staff)
	return boss != "" && boss == p.UserID, err
}

// printed is pd_request_form_pdf_view: the completed form, for whoever may
// open the request's files and for whoever is asked to act on it now.
func printed(c *desk.Call, id string) (string, []byte, error) {
	r, err := find(c, id, false)
	var said *desk.Refused
	if errors.As(err, &said) {
		return "", nil, pagegate.ErrNotAvailable
	}
	if err != nil {
		return "", nil, err
	}
	may, err := opensFiles(c, c.Q, c.Person, r.Staff)
	if err == nil && !may {
		switch r.Status {
		case toSupervisor:
			var who []string
			who, err = supervisors(c, r.Staff)
			may = slices.Contains(who, c.Person.UserID)
		case pendingFunding, accountabilityIn:
			may = c.Is(accountant)
		}
	}
	if err != nil {
		return "", nil, err
	}
	if !may {
		return "", nil, pagegate.ErrNotAvailable
	}
	f, err := r.paper(c)
	if err != nil {
		return "", nil, err
	}
	body, err := drawn(f)
	return "Staff Development Fund - " + r.Name + ".pdf", body, err
}

// paper fills the form's boxes (sdf_form.sheet).
func (r *request) paper(c *desk.Call) (*paper, error) {
	var payer string
	var paidAt *time.Time
	if _, err := c.One(`SELECT COALESCE(d.disbursed_by, ''), d.disbursed_at FROM pd_disbursement d JOIN pd_fund_request f ON f.id = d.fund_request_id
 WHERE f.request_id = $1 ORDER BY d.disbursed_at LIMIT 1`, []any{r.ID}, &payer, &paidAt); err != nil {
		return nil, err
	}
	names, err := c.Pairs(`SELECT id, name FROM "user" WHERE id = ANY($1)`, []string{r.SupervisorBy, r.HRBy, r.CDBy, payer})
	if err != nil {
		return nil, err
	}
	signed := func(who string, at *time.Time) signature {
		if !names.Has(who) {
			return signature{}
		}
		s := signature{Name: names.Label(who)}
		if at != nil {
			s.Day = at.In(c.Zone).Format(time.DateOnly)
		}
		return s
	}
	f := &paper{Name: r.Name, Position: r.Position, Manager: r.Supervisor, Purpose: r.Purpose, Start: r.Start.Format(time.DateOnly), End: r.End.Format(time.DateOnly),
		Duration: r.Duration, Title: r.Course, Impact: r.Relevance, Cost: amount(r.Total, r.Currency), Asked: amount(r.Requested, r.Currency), FY: r.FY,
		Note: r.SupervisorNote, Lead: signed(r.SupervisorBy, r.SupervisorAt), HR: signed(r.HRBy, r.HRAt), Director: signed(r.CDBy, r.CDAt), Paid: signed(payer, paidAt)}
	if r.Local != nil && *r.Local != 0 {
		f.Asked = amount(*r.Local, r.LocalCurrency)
	}
	if f.Lead.Name == "" {
		f.Lead = signature{Name: r.Supervisor}
	}
	switch {
	case r.Status == rejected:
		f.Decision, f.Note = "denied", cmp.Or(r.CDNote, r.HRNote, r.SupervisorNote)
	case r.SupervisorAt != nil && !desk.Among(r.Status, fromSupervisor, draft):
		f.Decision = "approved"
	}
	var allowance int64
	if _, err := c.One(`SELECT annual_allocation FROM pd_allocation WHERE staff_id = $1 AND fy = $2`, []any{r.Staff, r.FY}, &allowance); err != nil {
		return nil, err
	}
	if r.HRAt != nil && !desk.Among(r.Status, fromHR, rejected) && allowance != 0 {
		used, err := spoken(c, r.Staff, r.FY)
		if err != nil {
			return nil, err
		}
		f.Entitlement, f.Balance = desk.Thousands(allowance/100), desk.Thousands(max(0, allowance-used)/100)
	}
	return f, nil
}
