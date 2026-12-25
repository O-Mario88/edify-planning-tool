package partnerprofile

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// The partner engagement log: the meetings, orientations and quality
// follow-ups a Programme Lead or the Country Director holds with a Partner
// (partner_engagement_views over apps.partners.engagement_services).

const (
	engagementBase = "/partner-engagements"
	// registerLimit and improvementsShown are the register's own limits,
	// observationsShown how many waiting observations it lists.
	registerLimit     = 500
	improvementsShown = 120
	observationsShown = 5
	qualityFollowUp   = "quality_follow_up"
)

// engagement is one record of the log.
type engagement struct {
	id, author, authorName, partner, partnerName, partnerLogin string
	kind, subject, notes, improvements, finding                string
	source, sourceSubject                                      string
	held                                                       time.Time
	due                                                        *time.Time
	done, shared                                               *time.Time
}

func records(p auth.Principal) bool { return slices.Contains(rules.EngagementRecorders, p.ActiveRole) }

// editable is is_editable.
func (e engagement) editable() bool { return e.done == nil && e.shared == nil }

func (e engagement) kindLabel() string { return rules.EngagementKinds.label(e.kind, e.kind) }

// sharedDay is the stored moment's own (UTC) day, as Django formats it.
func (e engagement) sharedDay() string {
	if e.shared == nil {
		return ""
	}
	return e.shared.UTC().Format(dayText)
}

// readEngagements is engagements_visible_to, newest first: one record's
// when id is given, one Partner's when partnerID is.
func readEngagements(ctx context.Context, db schooldirectory.Querier, p auth.Principal, partnerID, id string) ([]engagement, error) {
	where, args, err := partneroversight.EngagementsVisible(ctx, db, p, "$3")
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `
SELECT e.id, e.author_id, COALESCE(u.name, ''), e.partner_id, pt.name, COALESCE(pt.user_id, ''), e.kind, e.subject, e.notes, e.agreed_improvements,
  e.follow_up_note, COALESCE(e.source_engagement_id, ''), COALESCE(o.subject, ''), e.held_on, e.follow_up_due, e.follow_up_done_at, e.shared_with_partner_at
FROM partner_engagement e JOIN partner pt ON pt.id = e.partner_id
LEFT JOIN "user" u ON u.id = e.author_id LEFT JOIN cce_regional_engagement o ON o.id = e.source_engagement_id
WHERE ($1 = '' OR e.partner_id = $1) AND ($2 = '' OR e.id = $2) AND `+where+fmt.Sprintf(`
ORDER BY e.held_on DESC, e.created_at DESC LIMIT %d`, registerLimit), append([]any{partnerID, id}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("partnerprofile: reading the engagements: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (engagement, error) {
		var e engagement
		err := row.Scan(&e.id, &e.author, &e.authorName, &e.partner, &e.partnerName, &e.partnerLogin, &e.kind, &e.subject, &e.notes, &e.improvements,
			&e.finding, &e.source, &e.sourceSubject, &e.held, &e.due, &e.done, &e.shared)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("partnerprofile: reading an engagement: %w", err)
	}
	return list, nil
}

var errNoEngagement = errors.New("partnerprofile: no such engagement for this reader")

func (s *Service) engagement(ctx context.Context, p auth.Principal, id string) (engagement, error) {
	list, err := readEngagements(ctx, s.db, p, "", id)
	if err != nil {
		return engagement{}, err
	}
	if id == "" || len(list) == 0 {
		return engagement{}, errNoEngagement
	}
	return list[0], nil
}

// register is what the page shows of the log: its blocks, and the way in to
// what a To-Do or a notice asked for.
type register struct{ asked, blocks []*screensv1.PageBlock }

func (s *Service) engagements(ctx context.Context, p auth.Principal, pt partner, query url.Values) (register, error) {
	list, err := readEngagements(ctx, s.db, p, pt.id, "")
	if err != nil || (len(list) == 0 && !records(p)) {
		return register{}, err
	}
	waiting, err := partneroversight.OpenObservations(ctx, s.db, p, pt.id)
	if err != nil {
		return register{}, err
	}
	out := register{asked: askedFor(p, pt, list, query)}
	if len(waiting) > 0 {
		out.blocks = append(out.blocks, waitingList(waiting))
	}
	out.blocks = append(out.blocks, engagementTable(p, pt, list, s.today(), query))
	return out, nil
}

// askedFor is autoload_drawer: the drawer a To-Do's or a notice's link names,
// offered at the top of the page.
func askedFor(p auth.Principal, pt partner, list []engagement, query url.Values) []*screensv1.PageBlock {
	href, label := "", ""
	if id := strings.TrimSpace(query.Get("engagement")); id != "" {
		i := slices.IndexFunc(list, func(e engagement) bool { return e.id == id })
		if i < 0 {
			return nil
		}
		href, label = engagementBase+"/"+url.PathEscape(id), "Open: "
		switch strings.TrimSpace(query.Get("step")) {
		case "follow-up":
			href, label = href+stepFollowUp, "Close the follow-up: "
		case "share":
			href, label = href+stepShare, "Share with the partner: "
		}
		label += list[i].subject
	} else if query.Get("record") != "" && records(p) {
		href, label = newEngagement(pt.id, strings.TrimSpace(query.Get("source"))), "Record a partner engagement"
	} else {
		return nil
	}
	return []*screensv1.PageBlock{panel("Partner engagement", &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{
		Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: label, Href: href, Drawer: true}}}}})}
}

// newEngagement is the record drawer's address, for an observation when one
// prompted it.
func newEngagement(partnerID, source string) string {
	q := url.Values{"partner": {partnerID}}
	if source != "" {
		q.Set("source", source)
		q.Set("kind", qualityFollowUp)
	}
	return engagementBase + stepNew + "?" + q.Encode()
}

func waitingList(list []partneroversight.OpenObservation) *screensv1.PageBlock {
	n := len(list)
	l := &screensv1.PageList{Title: "Regional Lead observations waiting on the partner", Subtitle: fmt.Sprintf(
		"The Regional Lead asked for work with %s after observing %d training%s, and no engagement has been recorded since.",
		plural(n, "a partner", "partners"), n, plural(n, "", "s"))}
	for _, o := range list[:min(n, observationsShown)] {
		l.Items = append(l.Items, &screensv1.PageListItem{Title: o.PartnerName, Tone: "caution",
			Lines:   []string{o.Label + " · observed " + o.Held.Format(dayText)},
			Actions: []*screensv1.PageAction{drawer("button", "Follow up", newEngagement(o.Partner, o.ID))}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: l}}
}

func engagementTable(p auth.Principal, pt partner, list []engagement, today time.Time, query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(list), pageSize, query, "engagement_page")
	empty := "No partner engagements to show. Engagements a Programme Lead or the Country Director records with this partner appear here."
	if records(p) {
		empty = "No partner engagements recorded. Record a review meeting, an orientation on Edify's CCE framework or a training quality follow-up once it has happened."
	}
	t := table("Partner engagements", "Meetings, orientations and quality follow-ups that build the partner's capacity", "", empty,
		"Engagement", "Partner", "Kind", "Held", "Agreed improvements", "Follow-up", "Shared with partner")
	t.Pager = page.Pager
	if records(p) {
		t.EmptyAction = drawer("record", "Record engagement", newEngagement(pt.id, ""))
	}
	// A Programme Lead's are all their own.
	authors := p.ActiveRole != rbac.ProgramLead
	if authors {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: "Recorded by"})
	}
	t.Columns = append(t.Columns, &screensv1.PageColumn{Label: "Actions"})
	for _, e := range list[page.Start:page.End] {
		improvements := []rune(e.improvements)
		state, tone := partneroversight.FollowUpState(e.due, e.done != nil, today)
		shared := toned("Not shared", "")
		if e.shared != nil {
			shared = toned("Shared "+e.sharedDay(), "success")
		}
		cells := []*screensv1.PageCell{{Text: e.subject, Strong: true}, cell(e.partnerName), cell(e.kindLabel()), cell(e.held.Format(dayText)),
			cell(string(improvements[:min(len(improvements), improvementsShown)])), toned(state, strings.TrimPrefix(tone, "neutral")), shared}
		if authors {
			cells = append(cells, cell(e.authorName))
		}
		base := engagementBase + "/" + url.PathEscape(e.id)
		actions := []*screensv1.PageAction{drawer("button", "Open", base)}
		if e.author == p.UserID {
			if e.due != nil && e.done == nil && !e.due.After(today) {
				actions = append(actions, drawer("button", "Follow up", base+stepFollowUp))
			}
			if e.shared == nil {
				actions = append(actions, drawer("button", "Share", base+stepShare))
			}
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: append(cells, &screensv1.PageCell{Actions: actions})})
	}
	return tableBlock(t)
}
