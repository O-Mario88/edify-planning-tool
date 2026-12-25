package uploadcenter

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

// NewDocumentPath is New Policy or Manual (documents.views.new_document_view,
// pages/documents/new_document.html) as the feed reads its one form: the
// document's details, the acknowledgement it asks of readers and how it is
// delivered; with ?kind=training, New Training Resource (its training types
// and no acknowledgement). A reader without the kind's create permission is redirected, which Go hands
// on.
const NewDocumentPath = "/uploads/new"

const (
	titleMaxLength     = 255
	readingMinutes     = "1"
	readingMinutesMin  = 1
	readingMinutesMax  = 180
	acknowledgementMin = 1
	newDocumentKey     = "form"
	reasonMaxLength    = 512
	slugMaxLength      = 200
	defaultStatement   = "I confirm that I have had access to this document, have reviewed it, and agree to comply with the requirements applicable to my role."
)

func newDocumentPage(training bool) *screensv1.GetPageResponse {
	heading := func(h string) *screensv1.PageFormItem {
		return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Heading{Heading: h}}
	}
	text := func(t string) *screensv1.PageFormItem {
		return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Text{Text: t}}
	}
	field := func(f *screensv1.DrawerField) *screensv1.PageFormItem {
		return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}}
	}
	plain := func(name, kind string) *screensv1.PageFormItem {
		return field(&screensv1.DrawerField{Name: name, Kind: kind})
	}
	checked := func(name string) *screensv1.PageFormItem {
		return field(&screensv1.DrawerField{Name: name, Kind: "checkbox", Value: "on"})
	}
	maxLength := int32(titleMaxLength)
	types := &screensv1.DrawerField{Name: "document_type", Kind: "select"}
	choices, title := rules.NewDocumentTypes, "New Policy or Manual"
	if training {
		choices, title = rules.NewTrainingTypes, "New Training Resource"
	}
	for i, t := range choices {
		if i == 0 {
			types.Value = t[0] // no choice is marked: the first is the one sent
		}
		types.Options = append(types.Options, &screensv1.DrawerOption{Value: t[0], Label: t[1]})
	}
	audience := &screensv1.DrawerField{Name: "target_roles", Label: "Who is this for?", Kind: "checklist",
		Help: "A document with no audience reaches nobody — it is not published to everyone by default."}
	for _, r := range rules.RoleChoices {
		audience.Options = append(audience.Options, &screensv1.DrawerOption{Value: r, Label: r})
	}
	dueMin, minutesMin, minutesMax := float64(acknowledgementMin), float64(readingMinutesMin), float64(readingMinutesMax)
	form := &screensv1.PageForm{
		Items: []*screensv1.PageFormItem{
			heading("Document details"),
			text("What it is, who it is for and the file readers open."),
			field(&screensv1.DrawerField{Name: "title", Kind: "text", Required: true, MaxLength: &maxLength}),
			field(types),
			field(&screensv1.DrawerField{Name: "description", Kind: "textarea", Required: true,
				Placeholder: "What this is, in plain language. Readers see this in the Help Center and on the agreement page."}),
			field(audience),
			plain("effective_date", "date"), plain("review_date", "date"), plain("expiry_date", "date"),
			field(&screensv1.DrawerField{Name: "file", Kind: "file", Required: true}),
		},
		SubmitLabel: "Save draft", Key: newDocumentKey,
	}
	if !training {
		form.Items = append(form.Items,
			heading("Acknowledgement What a reader must do before this counts as read."),
			plain("acknowledgement_required", "checkbox"), plain("agreement_required", "checkbox"),
			plain("comment_required", "checkbox"), plain("blocks_application_access", "checkbox"),
			plain("acknowledgement_reason", "text"),
			field(&screensv1.DrawerField{Name: "acknowledgement_due_days", Kind: "number", Min: &dueMin}),
			field(&screensv1.DrawerField{Name: "required_reading_minutes", Kind: "number", Value: readingMinutes, Required: true,
				Min: &minutesMin, Max: &minutesMax}))
	}
	form.Items = append(form.Items,
		heading("Delivery How readers may take the document away, and where it is found."),
		checked("download_allowed"), checked("print_allowed"), checked("help_visible"),
		plain("help_keywords", "text"))
	return &screensv1.GetPageResponse{
		Header: &screensv1.PageHeader{BackLabel: "Back to Upload Center", BackHref: PagePath, Title: title,
			Description: "This creates a draft. It reaches nobody until it has been reviewed and published."},
		Blocks:  []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Form{Form: form}}},
		WebPath: NewDocumentPath,
	}
}

func listed(choices [][2]string, value string) bool {
	return slices.ContainsFunc(choices, func(c [2]string) bool { return c[0] == value })
}

// create is new_document_view's save: the draft, who it is for and its first
// version, all or none of them.
func (d *Desk) create(ctx context.Context, p auth.Principal, v map[string]string, origin activities.Origin) (said, next string, err error) {
	var kept, title, slug string
	err = d.run(ctx, p, origin, func(s *save) error {
		doors := rules.Roles[p.ActiveRole]
		kind := v["document_type"]
		training := listed(rules.NewTrainingTypes, kind)
		if !training && !listed(rules.NewDocumentTypes, kind) {
			return refuse("Choose a document type.")
		}
		if (training && !doors.TrainingCreate) || (!training && !doors.DocumentsCreate) || !rbac.Grants(p.ActiveRole, "documents.manage_audience") {
			return refuse("You cannot create this kind of document.")
		}
		title = cut(strings.TrimSpace(v["title"]), titleMaxLength)
		if title == "" {
			return refuse("A title is required.")
		}
		description := strings.TrimSpace(v["description"])
		if description == "" {
			return refuse("A description is required — it is what readers see in the Help Center and on the agreement page.")
		}
		minutes, err := wholeNumber(v["required_reading_minutes"])
		if err != nil {
			return refuse("Required active reading time must be whole minutes.")
		}
		if minutes < 0 {
			return refuse("Required active reading time cannot be negative.")
		}
		acknowledged, agreed := ticked(v["acknowledgement_required"]), ticked(v["agreement_required"])
		if (acknowledged || agreed) && minutes == 0 {
			return refuse("Set the required active reading time for this policy or manual.")
		}
		var due any
		days, err := wholeNumber(v["acknowledgement_due_days"])
		if err != nil || days < 0 {
			return refuse("Enter the days allowed for the acknowledgement as a whole number.")
		}
		if days > 0 {
			due = days
		}
		if slug, err = s.freeSlug(ctx, title); err != nil {
			return err
		}
		keywords, err := json.Marshal(commaList(v["help_keywords"]))
		if err != nil {
			return err
		}
		id := cuid.New()
		if err := s.exec(ctx, "filing the document", `INSERT INTO document_asset (id, created_at, updated_at, title, slug, description, document_type,
  category, owner_id, country, confidentiality, status, acknowledgement_required, agreement_required, comment_required, agreement_statement,
  acknowledgement_reason, blocks_application_access, require_reacknowledgement_on_new_version, acknowledgement_due_days,
  required_reading_minutes, download_allowed, print_allowed, help_visible, help_category, help_keywords, created_by)
VALUES ($1, $2, $2, $3, $4, $5, $6, '', $7, '', 'role_restricted', 'draft', $8, $9, $10, $11, $12, $13, true, $14, $15, $16, $17, $18, '', $19, $7)`,
			id, s.now, title, slug, description, kind, p.UserID, acknowledged, agreed, ticked(v["comment_required"]), defaultStatement,
			cut(v["acknowledgement_reason"], reasonMaxLength), ticked(v["blocks_application_access"]), due, minutes,
			ticked(v["download_allowed"]), ticked(v["print_allowed"]), ticked(v["help_visible"]), string(keywords)); err != nil {
			return err
		}
		if err := s.log(ctx, "documents.created", "document", id, "", map[string]any{"title": title, "type": kind}); err != nil {
			return err
		}
		if err := s.audience(ctx, id, commaList(v["target_roles"])); err != nil {
			return err
		}
		_, err = s.fileVersion(ctx, id, v, true, &kept)
		return err
	})
	d.settleFile(ctx, kept, err)
	if err != nil {
		return "", "", err
	}
	return "“" + title + "” saved as a draft. Submit it for review when it is ready.", "/documents/" + slug + "/manage", nil
}

// audience is DocumentService.set_audience for a document that has none yet:
// one rule for each role ticked.
func (s *save) audience(ctx context.Context, document string, roles []string) error {
	for _, role := range roles {
		if !slices.Contains(rules.RoleChoices, role) {
			return refuse("Choose who this is for from the list.")
		}
		if err := s.exec(ctx, "saying who the document is for", `INSERT INTO document_audience_rule (id, created_at, updated_at, document_id, role,
  country, region_id, team_lead_staff_id, partner_id, project_id, user_id) VALUES ($1, $2, $2, $3, $4, '', '', '', '', '', '')`,
			cuid.New(), s.now, document, role); err != nil {
			return err
		}
	}
	return s.log(ctx, "documents.audience_changed", "document", document, "", map[string]any{"rules": len(roles)})
}

// freeSlug is the title's slug, numbered when another document has it.
func (s *save) freeSlug(ctx context.Context, title string) (string, error) {
	base := cut(slugOf(title), slugMaxLength)
	if base == "" {
		base = "document"
	}
	slug := base
	for n := 2; ; n++ {
		var taken bool
		if err := s.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM document_asset WHERE slug = $1)`, slug).Scan(&taken); err != nil {
			return "", fmt.Errorf("uploadcenter: naming the document's address: %w", err)
		}
		if !taken {
			return slug, nil
		}
		slug = fmt.Sprintf("%s-%d", base, n)
	}
}

func wholeNumber(raw string) (int32, error) {
	if raw = strings.TrimSpace(raw); raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	return int32(n), err
}

func commaList(raw string) []string {
	kept := []string{}
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			kept = append(kept, item)
		}
	}
	return kept
}
