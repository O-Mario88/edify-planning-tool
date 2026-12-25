package activitypages

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// File is one evidence record as a page lists it.
type File struct {
	ID, Name, Kind, Mime, Notes string
	Size                        *int64
	At                          time.Time
}

// Files are evidence_records_for_activity: the activity's files that are not
// quarantined, latest first.
func Files(ctx context.Context, db schooldirectory.Querier, activityID string) ([]File, error) {
	rows, err := db.Query(ctx, `SELECT id, COALESCE(NULLIF(original_name, ''), 'Evidence file'), kind, COALESCE(mime_type, ''), btrim(COALESCE(notes, '')), file_size::bigint, created_at
FROM evidence_record WHERE activity_id = $1 AND NOT quarantined ORDER BY created_at DESC, id`, activityID)
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the evidence files: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[File])
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the evidence files: %w", err)
	}
	return out, nil
}

// Item is the file as a page's list draws it: a PDF or a photo opens beside
// the page, and any file downloads.
func (f File) Item(view, download string) *screensv1.PageListItem {
	at := "/api/evidence/" + f.ID + "/file"
	item := &screensv1.PageListItem{Title: f.Name, Lines: []string{
		kindLabel(f.Kind) + " • " + iapages.Filesize(f.Size), "Uploaded " + local(f.At).Format(day)}}
	if f.Notes != "" {
		item.Lines = append(item.Lines, "“"+f.Notes+"”")
	}
	if f.Mime == "application/pdf" || strings.HasPrefix(f.Mime, "image/") {
		item.Actions = append(item.Actions, &screensv1.PageAction{Key: "button", Label: view, Primary: true, Enabled: true, Href: at})
	}
	item.Actions = append(item.Actions, &screensv1.PageAction{Key: "button", Label: download, Enabled: true, Href: at + "?download=1", Download: true})
	return item
}

// kindLabel is EvidenceKind's words.
func kindLabel(kind string) string {
	words := strings.Split(kind, "_")
	for i, w := range words {
		switch w {
		case "ssa", "pdf":
			words[i] = strings.ToUpper(w)
		case "":
		default:
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// List is a page's list of evidence files.
func List(title, empty, view, download string, files []File) *screensv1.PageBlock {
	list := &screensv1.PageList{Title: title, Empty: empty, Count: strconv.Itoa(len(files))}
	for _, f := range files {
		list.Items = append(list.Items, f.Item(view, download))
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}
}

// handedIn are the statuses the packet's checklist counts as completed.
var handedIn = map[string]bool{"completed": true, "submitted_to_pl": true, "awaiting_ia_verification": true, "ia_verified": true, "accountant_confirmed": true, "closed": true}

func (s *Service) packet(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, error) {
	a, err := s.mine(ctx, p, id)
	if err != nil {
		return nil, err
	}
	reached, err := myplan.EvidenceReached(ctx, s.db, p, id)
	if err != nil {
		return nil, err
	}
	if !reached {
		return nil, pagegate.ErrNotAvailable
	}
	files, err := Files(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	school, err := s.schoolFact(ctx, p, a)
	if err != nil {
		return nil, err
	}
	h := &screensv1.PageHeader{BackLabel: "My Plan", BackHref: "/my-plan", Eyebrow: "My Work", Title: "Evidence Proof Packet",
		Description: "The files and checks behind this activity.", Badges: []*screensv1.PageBadge{badge(a.label(), "primary")},
		Actions: []*screensv1.PageAction{{Key: "button", Label: "View Timeline", Enabled: true, Href: "/activities/" + id + "/timeline"}}}
	if a.status == "completed" {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "button", Label: "Submit for Review", Primary: true, Enabled: true, Drawer: true, Href: "/activities/" + id + "/submit"})
	}
	about := []*screensv1.PageFact{fact("Planned Date", plannedOr(a.planned, "—")), school}
	if a.code != "" {
		about = append(about, fact("School ID", a.code))
	}
	about = append(about, fact("Status", a.statusBadge().Text))
	return page(h, "/activities/"+id+"/evidence/detail",
		facts("Activity", about...),
		List("Uploaded Evidence Files", "No files. This activity is completed with its Salesforce ID.", "View", "Download", files),
		facts("Completeness Checklist",
			met("Activity Completed", handedIn[a.status], "Yes", "Pending"),
			met("Evidence Uploaded", a.evidence == "uploaded" || a.evidence == "accepted", "Yes", "Pending"),
			met("Salesforce Activity ID", a.salesforce != "", a.salesforce, "Missing"))), nil
}

func met(label string, yes bool, then, otherwise string) *screensv1.PageFact {
	if yes {
		return &screensv1.PageFact{Label: label, Value: then, Tone: "success"}
	}
	return &screensv1.PageFact{Label: label, Value: otherwise, Tone: "warning"}
}

func plannedOr(t *time.Time, none string) string {
	if t == nil {
		return none
	}
	return t.Format(day)
}
