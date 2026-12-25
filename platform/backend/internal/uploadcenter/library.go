package uploadcenter

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// documentPath is a document's viewer and its Manage page. A page opened by
// its own name (/documents/agreements) is answered before it.
var documentPath = regexp.MustCompile(`^/documents/([A-Za-z0-9_-]{1,255})(/manage)?$`)

// acknowledgementLimit is manage_document_view's [:100].
const acknowledgementLimit = 100

// asset is a DocumentAsset as its own pages and saves read it.
type asset struct {
	id, title, slug, description, docType, status   string
	owner, statement, reason                        string
	acknowledge, mandatory, commentRequired, blocks bool
	reacknowledge, download, print, helpVisible     bool
	minutes                                         int
	dueDays                                         *int
	currentVersion, helpArticle                     *string
	keywords                                        []byte
	rules                                           []rule
}

func (a asset) training() bool { return slices.Contains(rules.TrainingTypes, a.docType) }

// administered is services.administers: by the kind of document, never by
// holding any document permission.
func (a asset) administered(doors Role) bool {
	if a.training() {
		return doors.TrainingCreate
	}
	return doors.DocumentsCreate
}

func (a asset) readable() bool { return slices.Contains(readableStatuses, a.status) }

func (a asset) typeLabel() string {
	for _, list := range [][][2]string{rules.NewDocumentTypes, rules.NewTrainingTypes} {
		for _, t := range list {
			if t[0] == a.docType {
				return t[1]
			}
		}
	}
	return a.docType
}

// version is a DocumentVersion.
type version struct {
	id, filename, extension, uri, mime      string
	previewStatus, previewURI, previewError string
	scan, decision, uploadedBy              string
	number                                  int
	material                                bool
	pages                                   *int
	effective, review, expiry               *time.Time
	reviewed, published, superseded         *time.Time
}

// errNoDocument is a document that does not exist, or one the reader may
// not know exists.
var errNoDocument = errors.New("uploadcenter: no such document")

// readAsset reads a document by a column (slug or id) with its audience.
func readAsset(ctx context.Context, db schooldirectory.Querier, column, value string) (asset, error) {
	var a asset
	where := "d.slug = $1"
	if column == "id" {
		where = "d.id = $1"
	}
	err := db.QueryRow(ctx, `SELECT d.id, d.title, d.slug, d.description, d.document_type, d.status, COALESCE(d.owner_id, ''),
  d.agreement_statement, d.acknowledgement_reason, d.acknowledgement_required, d.acknowledgement_required OR d.agreement_required,
  d.comment_required, d.blocks_application_access, d.require_reacknowledgement_on_new_version, d.download_allowed, d.print_allowed,
  d.help_visible, d.required_reading_minutes, d.acknowledgement_due_days, d.current_version_id, d.help_article_id,
  COALESCE(d.help_keywords, '[]'::jsonb)
FROM document_asset d WHERE `+where, value).Scan(&a.id, &a.title, &a.slug, &a.description, &a.docType, &a.status, &a.owner,
		&a.statement, &a.reason, &a.acknowledge, &a.mandatory, &a.commentRequired, &a.blocks, &a.reacknowledge, &a.download,
		&a.print, &a.helpVisible, &a.minutes, &a.dueDays, &a.currentVersion, &a.helpArticle, &a.keywords)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, errNoDocument
	}
	if err != nil {
		return a, fmt.Errorf("uploadcenter: reading the document: %w", err)
	}
	audiences, err := audienceRules(ctx, db, []string{a.id})
	a.rules = audiences[a.id]
	return a, err
}

// readVersions reads a document's versions, newest number first.
func readVersions(ctx context.Context, db schooldirectory.Querier, document string) ([]version, error) {
	rows, err := db.Query(ctx, `SELECT id, original_filename, file_extension, uri, mime_type, preview_status, preview_uri, preview_error,
  scan_status, review_decision, COALESCE(uploaded_by, ''), version_number, material_change, page_count, effective_date, review_date,
  expiry_date, reviewed_at, published_at, superseded_at
FROM document_version WHERE document_id = $1 ORDER BY version_number DESC`, document)
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading the versions: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (version, error) {
		var v version
		return v, r.Scan(&v.id, &v.filename, &v.extension, &v.uri, &v.mime, &v.previewStatus, &v.previewURI, &v.previewError, &v.scan,
			&v.decision, &v.uploadedBy, &v.number, &v.material, &v.pages, &v.effective, &v.review, &v.expiry, &v.reviewed,
			&v.published, &v.superseded)
	})
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading the versions: %w", err)
	}
	return list, nil
}

// shown is document.current_version or document.versions.first().
func shown(a asset, versions []version) *version {
	if a.currentVersion != nil {
		for i := range versions {
			if versions[i].id == *a.currentVersion {
				return &versions[i]
			}
		}
	}
	if len(versions) > 0 {
		return &versions[0]
	}
	return nil
}

// readable is _readable_or_404: a document the reader administers, or one in
// force aimed at them. A miss is errNoDocument: whether a confidential
// policy exists is itself information.
func readable(ctx context.Context, db schooldirectory.Querier, p auth.Principal, column, value string, today time.Time) (asset, error) {
	a, err := readAsset(ctx, db, column, value)
	if err != nil {
		return a, err
	}
	return a, mayRead(ctx, db, p, a, today)
}

func mayRead(ctx context.Context, db schooldirectory.Querier, p auth.Principal, a asset, today time.Time) error {
	if a.administered(rules.Roles[p.ActiveRole]) {
		return nil
	}
	if !a.readable() {
		return errNoDocument
	}
	r, err := readerOf(ctx, db, p)
	if err != nil {
		return err
	}
	if !matches(a.rules, r, today) {
		return errNoDocument
	}
	return nil
}

// answerOf is the reader's acknowledgement of one version, or nil.
type answerOf struct {
	id, state string
	due       *time.Time
	active    int
	offline   bool
}

func readAnswer(ctx context.Context, db schooldirectory.Querier, versionID, user string) (*answerOf, error) {
	var x answerOf
	err := db.QueryRow(ctx, `SELECT id, state, due_date, active_reading_seconds, offline_attestation FROM document_acknowledgement
WHERE version_id = $1 AND user_id = $2`, versionID, user).Scan(&x.id, &x.state, &x.due, &x.active, &x.offline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading the reader's answer: %w", err)
	}
	return &x, nil
}

func notFound(err error) error {
	if errors.Is(err, errNoDocument) {
		return pagegate.ErrNotAvailable
	}
	return err
}

func para(t string) *screensv1.PagePanelItem { return text(t) }

const (
	trackedNote   = "Only foreground, focused time is counted. Agreement and reading completion are recorded separately."
	canonicalNote = "Only foreground, focused time is counted. You may finish the required reading on a later visit; your agreement is recorded separately."
)

// reading is the page's PageReader without its file.
func reading(a asset, v *version, x *answerOf) *screensv1.PageReader {
	r := &screensv1.PageReader{Title: a.title, RequiredSeconds: int32(a.minutes * 60), Note: trackedNote}
	if v != nil {
		r.VersionId = v.id
		if v.pages != nil {
			r.PageCount = int32(*v.pages)
		}
	}
	if x != nil {
		r.Required, r.ActiveSeconds, r.Reason = true, int32(x.active), a.reason
		if x.due != nil {
			if r.Reason != "" {
				r.Reason += " "
			}
			r.Reason += "Due " + x.due.Format("02 Jan 2006") + "."
		}
	}
	return r
}

// viewer is document_viewer_view: pages/documents/viewer.html, or
// canonical_document.html for the two agreements the application renders.
func (s *Service) viewer(ctx context.Context, p auth.Principal, slug string) (*screensv1.GetPageResponse, bool, error) {
	a, err := readable(ctx, s.db, p, "slug", slug, localDay(s.now()))
	if err != nil {
		return nil, true, notFound(err)
	}
	versions, err := readVersions(ctx, s.db, a.id)
	if err != nil {
		return nil, true, err
	}
	v := shown(a, versions)
	var x *answerOf
	if a.mandatory && v != nil {
		if x, err = readAnswer(ctx, s.db, v.id, p.UserID); err != nil {
			return nil, true, err
		}
	}
	if s.desk != nil {
		if err := s.desk.opened(ctx, p, a, v); err != nil {
			return nil, true, err
		}
	}
	web := "/documents/" + a.slug + "/"
	if a.slug == rules.Canonical.SafeguardingSlug || a.slug == rules.Canonical.CreedSlug {
		return &screensv1.GetPageResponse{Header: canonicalHeader(a, v), Blocks: canonicalBlocks(a, v, x, pagegate.DjangoAbsent(ctx)),
			WebPath: web}, true, nil
	}
	h := &screensv1.PageHeader{BackLabel: "Upload Center", BackHref: PagePath, Title: a.title, Description: a.description}
	r := reading(a, v, x)
	line := a.typeLabel()
	if v != nil {
		line = "Version " + strconv.Itoa(v.number)
		if v.effective != nil {
			line += " · Effective " + v.effective.Format("02 Jan 2006")
		}
		line += " · " + a.typeLabel()
		if v.pages != nil && *v.pages > 0 {
			line += fmt.Sprintf(" · %d pages", *v.pages)
		}
		switch {
		case v.previewStatus == "ready":
			r.PreviewHref = "/api/documents/" + a.slug + "/preview"
		case v.previewError != "":
			r.Unavailable = "This file could not be converted for in-app viewing. The original is unchanged and still available."
		default:
			r.Unavailable = "A preview is still being generated."
		}
		if a.download {
			r.DownloadHref = web + "download"
		}
		if a.print {
			r.PrintHref = "/api/documents/" + a.slug + "/print"
		}
	} else {
		r.Unavailable = "No file has been uploaded for this document yet."
	}
	if x != nil {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "agreement", Label: "Return to Agreement", Enabled: true, Href: AgreementPath})
	}
	return &screensv1.GetPageResponse{Header: h, Blocks: []*screensv1.PageBlock{
		{Kind: &screensv1.PageBlock_ScopeLine{ScopeLine: line}},
		{Kind: &screensv1.PageBlock_Reader{Reader: r}},
	}, WebPath: web}, true, nil
}

func canonicalHeader(a asset, v *version) *screensv1.PageHeader {
	h := &screensv1.PageHeader{Eyebrow: "Step 1 of 2 · Safeguarding commitment", Title: a.title, Description: a.description}
	if a.slug == rules.Canonical.CreedSlug {
		h.Eyebrow = "Step 2 of 2 · Our shared belief"
	}
	if v != nil {
		h.Badges = append(h.Badges, &screensv1.PageBadge{Text: "Version " + strconv.Itoa(v.number)})
	}
	h.Badges = append(h.Badges, &screensv1.PageBadge{Text: "Response required"})
	return h
}

// canonicalBlocks is the agreement's words, then what the reader's answer
// still asks of them.
func canonicalBlocks(a asset, v *version, x *answerOf, native bool) []*screensv1.PageBlock {
	creed := a.slug == rules.Canonical.CreedSlug
	r := reading(a, v, x)
	r.Inline, r.Note, r.Reason = true, canonicalNote, ""
	out := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Reader{Reader: r}}}
	if creed {
		we := []*screensv1.PagePanelItem{}
		for _, verse := range rules.Canonical.Scripture {
			we = append(we, para(verse[0]), para(verse[1]))
		}
		out = append(out, panel("We Believe", "", we...), panel("I Believe", "The Apostles’ Creed", para(rules.Canonical.Creed)))
	} else {
		var open *screensv1.PagePanel
		for _, line := range rules.Canonical.Safeguarding {
			if line[0] == "h2" || open == nil {
				b := panel("", "")
				open = b.GetPanel()
				out = append(out, b)
				if line[0] == "h2" {
					open.Title = line[1]
					continue
				}
			}
			switch line[0] {
			case "h3":
				open.Items = append(open.Items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: line[1]}})
			case "li":
				open.Items = append(open.Items, para("• "+line[1]))
			default:
				open.Items = append(open.Items, para(line[1]))
			}
		}
	}
	switch {
	case x == nil:
	case x.state == "pending":
		key := "/api/documents/acknowledge/" + x.id
		agree := &screensv1.PageForm{Title: a.statement, SubmitLabel: "I Accept → Continue", Key: key + "/agree", CanSave: native,
			Text: "Accepting continues to the Apostles’ Creed. If you do not accept, the next step remains locked."}
		decline := &screensv1.PageForm{Title: "I cannot accept this policy", SubmitLabel: "Submit without proceeding",
			Key: key + "/disagree", CanSave: native, Items: []*screensv1.PageFormItem{{Kind: &screensv1.PageFormItem_Field{
				Field: &screensv1.DrawerField{Name: "comment", Label: "Tell HR what needs clarification", Kind: "textarea", Required: true,
					Placeholder: "A reason is required when you do not accept."}}}}}
		if creed {
			agree.Title, agree.SubmitLabel = "Do you affirm this shared belief?", "I Believe → Enter Edify"
			agree.Text = "Selecting “I Believe” completes your first-time agreement and opens your Edify dashboard."
			decline.Title = "I do not believe this statement"
		}
		out = append(out, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: agree}},
			&screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: decline}})
	case x.state == "disagreed":
		out = append(out, panel("You have not accepted this document.", "Not accepted",
			para("HR and your Country Director have your reason. You can change your response at any time."),
			links(&screensv1.PageLink{Text: "Review and change my response", Href: RestrictedPath})))
	}
	return out
}

// pendingBlocks is one pending policy of the Policy Agreement Center with
// its response and attestation forms.
func pendingBlocks(x ack) []*screensv1.PageBlock {
	meta := "Version " + strconv.Itoa(x.version)
	if x.effective != nil {
		meta += " · effective " + x.effective.Format("02 Jan 2006")
	}
	if x.due != nil {
		meta += " · due " + x.due.Format("02 Jan 2006")
	}
	card := panel(x.title, meta, para(x.description))
	if x.reason != "" {
		card.GetPanel().Items = append(card.GetPanel().Items, &screensv1.PagePanelItem{
			Kind: &screensv1.PagePanelItem_Text{Text: "Why this is required: " + x.reason}, Lead: "Why this is required:"})
	}
	ls := []*screensv1.PageLink{{Text: "Read this document", Href: "/documents/" + x.slug + "/"}}
	if x.download {
		ls = append(ls, &screensv1.PageLink{Text: "Download", Href: "/documents/" + x.slug + "/download"})
	}
	_, label := x.completion()
	card.GetPanel().Items = append(card.GetPanel().Items, links(ls...),
		para(fmt.Sprintf("Active reading time %ds across %d session%s · %d minute%s required · %s. Only foreground, focused viewer time counts; agreement is recorded separately.",
			x.active, x.sessions, plural(x.sessions), x.required, plural(x.required), label)))
	comment := "Comment"
	if x.commentRequired {
		comment += " (required)"
	}
	nameLength := int32(typedNameMax)
	field := func(f *screensv1.DrawerField) *screensv1.PageFormItem {
		return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}}
	}
	respond := &screensv1.PageForm{Text: x.statement, SubmitLabel: "Submit response", Key: "/api/documents/acknowledge/" + x.id, CanSave: true,
		Items: []*screensv1.PageFormItem{
			field(&screensv1.DrawerField{Name: "choice", Label: "Your response", Kind: "select", Required: true, Options: []*screensv1.DrawerOption{
				{Value: "", Label: "Choose your response"}, {Value: "agree", Label: "I Agree"}, {Value: "disagree", Label: "I Disagree"}}}),
			field(&screensv1.DrawerField{Name: "comment", Label: comment, Kind: "textarea", Required: x.commentRequired,
				Placeholder: "Anything you want HR to know. This is private."}),
			field(&screensv1.DrawerField{Name: "typed_full_name", Label: "Type your full name", Kind: "text", MaxLength: &nameLength}),
		}}
	attest := &screensv1.PageForm{SubmitLabel: "I reviewed this outside the viewer", Key: "/api/documents/attest/" + x.id, CanSave: true,
		Items: []*screensv1.PageFormItem{field(&screensv1.DrawerField{Name: "note", Label: "How you reviewed this document", Kind: "text",
			Placeholder: "Reviewed with a screen reader / a printed copy"})}}
	return []*screensv1.PageBlock{card, {Kind: &screensv1.PageBlock_Form{Form: respond}}, {Kind: &screensv1.PageBlock_Form{Form: attest}}}
}

// unpublished is document.versions.filter(published_at__isnull=True).first().
func unpublished(versions []version) *version {
	for i := range versions {
		if versions[i].published == nil {
			return &versions[i]
		}
	}
	return nil
}

// manage is manage_document_view (pages/documents/manage_document.html): the
// document's lifecycle with what its state and the reader's permissions
// allow, its audience, its versions with the form for the next, and who has
// answered it.
func (s *Service) manage(ctx context.Context, p auth.Principal, slug string) (*screensv1.GetPageResponse, bool, error) {
	doors := rules.Roles[p.ActiveRole]
	if !doors.ManagePage {
		return nil, true, pagegate.ErrForbidden
	}
	a, err := readAsset(ctx, s.db, "slug", slug)
	if err != nil {
		return nil, true, notFound(err)
	}
	if !a.administered(doors) {
		return nil, true, pagegate.ErrNotAvailable
	}
	versions, err := readVersions(ctx, s.db, a.id)
	if err != nil {
		return nil, true, err
	}
	native := pagegate.DjangoAbsent(ctx)
	h := &screensv1.PageHeader{BackLabel: "Upload Center", BackHref: PagePath, Title: a.title,
		Description: a.typeLabel() + " · " + label(rules.DocumentStatuses, a.status),
		Actions:     []*screensv1.PageAction{{Key: "read", Label: "Open document", Enabled: true, Href: "/documents/" + a.slug + "/"}}}
	blocks := []*screensv1.PageBlock{panel("Lifecycle", "",
		para("Draft → Under Review → Approved → Published. A published version is never edited; a correction is a new version."))}
	blocks = append(blocks, lifecycleForms(a, unpublished(versions), doors, native)...)
	audience := panel("Audience", "")
	for _, r := range a.rules {
		audience.GetPanel().Items = append(audience.GetPanel().Items, para(r.String()))
	}
	if len(a.rules) == 0 {
		audience.GetPanel().Items = append(audience.GetPanel().Items,
			para("No audience set — this document currently reaches nobody and cannot be published."))
	}
	blocks = append(blocks, audience)
	if a.minutes > 0 {
		blocks = append(blocks, panel("Reading completion", "", para(fmt.Sprintf(
			"Readers complete this document after %d minute%s of active viewer time. Agreement is recorded separately.", a.minutes, plural(a.minutes)))))
	}
	blocks = append(blocks, versionsTable(versions), newVersionForm(native))
	answers, err := s.answers(ctx, a.id)
	if err != nil {
		return nil, true, err
	}
	if len(answers) > 0 {
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{Title: "Acknowledgements",
			Columns: []*screensv1.PageColumn{{Label: "Person"}, {Label: "Version"}, {Label: "State"}}, Rows: answers}}})
	}
	return &screensv1.GetPageResponse{Header: h, Blocks: blocks, WebPath: "/documents/" + a.slug + "/manage"}, true, nil
}

// The Manage page's forms: "document/<action>/<version>", so a decision is
// about the version the reader had in front of them.
const (
	manageForm    = "document/"
	newVersionKey = manageForm + "new-version"
	actionSubmit  = "submit"
	actionApprove = "approve"
	actionReturn  = "return"
	actionPublish = "publish"
)

func lifecycleForms(a asset, next *version, doors Role, native bool) []*screensv1.PageBlock {
	versionID := ""
	if next != nil {
		versionID = "/" + next.id
	}
	form := func(action, submit string, items ...*screensv1.PageFormItem) *screensv1.PageBlock {
		return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: &screensv1.PageForm{Items: items, SubmitLabel: submit,
			Key: manageForm + action + versionID, CanSave: native}}}
	}
	publisher := doors.DocumentsPublish
	if a.training() {
		publisher = doors.TrainingPublish
	}
	switch {
	case a.status == "draft" || a.status == "returned":
		return []*screensv1.PageBlock{form(actionSubmit, "Submit for review")}
	case a.status == "under_review" && doors.DocumentsReview:
		return []*screensv1.PageBlock{
			form(actionApprove, "Approve", &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: &screensv1.DrawerField{
				Name: "note", Label: "Review note", Kind: "text", Placeholder: "Review note"}}}),
			form(actionReturn, "Return for correction")}
	case a.status == "approved" && publisher:
		return []*screensv1.PageBlock{form(actionPublish, "Publish")}
	case !a.readable() || next == nil:
		return nil
	}
	// A document in force stays in force while its next version is reviewed:
	// the existing page draws no button for it, so the version could never
	// go out. The service allows each step, and these are its forms.
	switch {
	case next.decision == "approved" && publisher:
		return []*screensv1.PageBlock{form(actionPublish, fmt.Sprintf("Publish version %d", next.number))}
	case next.decision != "approved" && doors.DocumentsReview:
		return []*screensv1.PageBlock{
			form(actionApprove, fmt.Sprintf("Approve version %d", next.number), &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{
				Field: &screensv1.DrawerField{Name: "note", Label: "Review note", Kind: "text", Placeholder: "Review note"}}}),
			form(actionReturn, fmt.Sprintf("Return version %d for correction", next.number))}
	}
	return nil
}

func versionsTable(versions []version) *screensv1.PageBlock {
	t := &screensv1.PageTable{Title: "Versions", EmptyMessage: "No file has been uploaded for this document yet.",
		Columns: []*screensv1.PageColumn{{Label: "Version"}, {Label: "File"}, {Label: "Preview"}, {Label: "Scan"}, {Label: "Published"}, {Label: "Review due"}, {Label: "Expires"}}}
	for _, v := range versions {
		published := "Not published"
		if v.published != nil {
			published = dayOf(v.published)
			if v.superseded != nil {
				published += " · superseded"
			}
		}
		preview := label(rules.PreviewStatuses, v.previewStatus)
		if v.previewError != "" {
			preview += ": " + v.previewError
		}
		day := func(d *time.Time) string {
			if d == nil {
				return "—"
			}
			return d.Format("02 Jan 2006")
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: "v" + strconv.Itoa(v.number)}, {Text: v.filename},
			{Text: preview}, {Text: v.scan}, {Text: published}, {Text: day(v.review)}, {Text: day(v.expiry)}}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}
}

func newVersionForm(native bool) *screensv1.PageBlock {
	field := func(f *screensv1.DrawerField) *screensv1.PageFormItem {
		return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}}
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: &screensv1.PageForm{Title: "Upload a new version",
		Text:        "The published version stays live and readable until this one is reviewed and published in its place.",
		SubmitLabel: "Upload version", Key: newVersionKey, CanSave: native, Items: []*screensv1.PageFormItem{
			field(&screensv1.DrawerField{Name: "file", Label: "File", Kind: "file", Required: true, FilePurpose: "document"}),
			field(&screensv1.DrawerField{Name: "effective_date", Label: "Effective date", Kind: "date"}),
			field(&screensv1.DrawerField{Name: "review_date", Label: "Review date", Kind: "date"}),
			field(&screensv1.DrawerField{Name: "expiry_date", Label: "Expiry date", Kind: "date"}),
			field(&screensv1.DrawerField{Name: "change_summary", Label: "What changed", Kind: "textarea"}),
			field(&screensv1.DrawerField{Name: "material_change", Label: "Material change — everyone must acknowledge it again", Kind: "checkbox", Value: "on"}),
		}}}}
}

func (s *Service) answers(ctx context.Context, document string) ([]*screensv1.PageRow, error) {
	rows, err := s.db.Query(ctx, `SELECT COALESCE(NULLIF(u.name, ''), a.user_id), v.version_number, a.state
FROM document_acknowledgement a JOIN document_version v ON v.id = a.version_id LEFT JOIN "user" u ON u.id = a.user_id
WHERE a.document_id = $1 ORDER BY a.created_at DESC LIMIT $2`, document, acknowledgementLimit)
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading the answers: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*screensv1.PageRow, error) {
		var who, state string
		var number int
		if err := r.Scan(&who, &number, &state); err != nil {
			return nil, err
		}
		return &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: who}, {Text: "v" + strconv.Itoa(number)},
			{Text: label(rules.AcknowledgementStates, state)}}}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading the answers: %w", err)
	}
	return list, nil
}
