package oldaddress

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// A To-Do or a notification names a record on a register's address
// (?open=<id>): the page opens with that record's drawer on top, as the
// existing pages' autoload_drawer does. An arrival is one such page: the
// parameters that only open the drawer, and the drawer they ask for.
type arrival struct {
	drops  []string
	drawer func(ctx context.Context, db Querier, p auth.Principal, q url.Values) (string, error)
}

// Querier reads the one record whose drawer depends on how it stands.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// opened is the drawer of the record ?open= names, under base.
func opened(base, end string, steps ...string) arrival {
	return arrival{drops: []string{"open", "step"}, drawer: func(_ context.Context, _ Querier, _ auth.Principal, q url.Values) (string, error) {
		id := plain(q.Get("open"))
		if id == "" {
			return "", nil
		}
		if step := q.Get("step"); slices.Contains(steps, step) {
			return base + id + "/" + step, nil
		}
		return base + id + end, nil
	}}
}

// named is an arrival whose links name the record by key as well as by
// ?open= (an officer's guidance notice and To-Do: ?guidance=<id>).
func named(key string, a arrival) arrival {
	open := a.drawer
	a.drops = append(a.drops, key)
	a.drawer = func(ctx context.Context, db Querier, p auth.Principal, q url.Values) (string, error) {
		if q.Get("open") == "" && q.Get(key) != "" {
			q = url.Values{"open": {q.Get(key)}}
		}
		return open(ctx, db, p, q)
	}
	return a
}

// plain is a record's id as an address may carry it; empty for anything else.
func plain(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 64 {
		return ""
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return ""
		}
	}
	return id
}

const (
	coachingPage = "/team/coaching"
	guidancePage = "/priorities/guidance"
	reviewQueue  = "/pl/review-queue"
)

// orNew is an arrival that also opens a new record's form (?open=new) with
// what the link fills in, for the role that writes it.
func orNew(base, role string, prefill []string, steps ...string) arrival {
	record := opened(base+"/", "", steps...)
	return arrival{drops: append([]string{"open", "step"}, prefill...), drawer: func(ctx context.Context, db Querier, p auth.Principal, q url.Values) (string, error) {
		if strings.TrimSpace(q.Get("open")) != "new" {
			return record.drawer(ctx, db, p, q)
		}
		if p.ActiveRole != role {
			return "", nil
		}
		kept := url.Values{}
		for _, name := range append([]string{"cceo"}, prefill...) {
			if value := strings.TrimSpace(q.Get(name)); value != "" {
				kept.Set(name, value)
			}
		}
		return join(base+"/new", kept), nil
	}}
}

// notFor is an arrival one role's page answers itself.
func notFor(role string, a arrival) arrival {
	open := a.drawer
	a.drawer = func(ctx context.Context, db Querier, p auth.Principal, q url.Values) (string, error) {
		if p.ActiveRole == role {
			return "", nil
		}
		return open(ctx, db, p, q)
	}
	return a
}

// arrivals are the pages by their path without a closing slash.
var arrivals = map[string]arrival{
	coachingPage:                  orNew(coachingPage, "Program Lead", []string{"kind", "debrief", "activity"}, "share", "follow-up"),
	guidancePage:                  orNew(guidancePage, "Program Lead", nil, "edit", "issue", "review", "withdraw"),
	"/priorities":                 named("guidance", opened(guidancePage+"/", "/acknowledge")),
	"/my-coaching":                opened("/my-coaching/", ""),
	"/cce-leadership/engagements": opened("/cce-leadership/engagements/", ""),
	"/cce-leadership/feedback":    opened("/cce-leadership/feedback/", ""),
	"/cce-leadership/coaching":    opened("/cce-leadership/coaching/", ""),
	"/cce-leadership/reports":     opened("/cce-leadership/reports/", ""),
	"/ia/learning":                opened("/ia/learning/findings/", "/"),
	"/ia/stories":                 opened("/ia/stories/", "/"),
	"/ia/lending-evidence":        opened("/ia/lending-evidence/conclusions/", "/"),
	// A Programme Lead is sent on to their dashboard first, which opens it.
	reviewQueue: notFor("Program Lead", opened(reviewQueue+"/", "/drawer")),
	"/ia/school-evidence": {drops: []string{"open"}, drawer: func(_ context.Context, _ Querier, _ auth.Principal, q url.Values) (string, error) {
		kind, id := kindAndID(q)
		if id == "" {
			return "", nil
		}
		return "/ia/school-evidence/" + kind + "/" + id + "/", nil
	}},
	"/ia/framework": {drops: []string{"open"}, drawer: frameworkRecord},
	"/quality-checks": {drops: []string{"resolve"}, drawer: func(_ context.Context, _ Querier, _ auth.Principal, q url.Values) (string, error) {
		if id := plain(q.Get("resolve")); id != "" {
			return "/quality-checks?resolve=" + id, nil
		}
		return "", nil
	}},
	"/partner-oversight": engagement(func(q url.Values) string { return plain(q.Get("partner")) }),
	// A Programme Lead's completions waiting for review are a tab of their
	// dashboard, whose own address travels inside pm=.
	dashboard: {drops: []string{"pm"}, drawer: func(_ context.Context, _ Querier, _ auth.Principal, q url.Values) (string, error) {
		inner, err := url.ParseQuery(q.Get("pm"))
		if err != nil || inner.Get("view") != "execution" {
			return "", nil
		}
		if id := plain(inner.Get("open")); id != "" {
			return reviewQueue + "/" + id + "/drawer", nil
		}
		return "", nil
	}},
}

// kindAndID splits ?open=<kind>-<id>.
func kindAndID(q url.Values) (kind, id string) {
	kind, id, _ = strings.Cut(strings.TrimSpace(q.Get("open")), "-")
	if plain(kind) == "" {
		return "", ""
	}
	return kind, plain(id)
}

// frameworkRecord is ia_framework_views._autoload: an outcome area, an
// indicator, or a rule: its review while it waits for one, else its history.
func frameworkRecord(ctx context.Context, db Querier, _ auth.Principal, q url.Values) (string, error) {
	kind, id := kindAndID(q)
	if id == "" {
		return "", nil
	}
	switch kind {
	case "area":
		return "/ia/framework/areas/" + id + "/", nil
	case "indicator":
		return "/ia/framework/indicators/" + id + "/", nil
	case "rule":
		var status, item string
		err := db.QueryRow(ctx, `SELECT status, COALESCE(catalogue_item_id, '') FROM activity_intervention_mapping WHERE id = $1`, id).Scan(&status, &item)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("oldaddress: reading a planning rule: %w", err)
		}
		if status == "in_review" {
			return "/priorities/ssa-mapping/rules/" + id + "/review", nil
		}
		return "/priorities/ssa-mapping/" + item + "/history", nil
	}
	return "", nil
}

// engagement is partner_engagement_views.autoload_drawer: an engagement with
// a training partner (?engagement=<id>, with the step to take), or the form
// that records one (?record=1, from the observation it answers).
func engagement(partner func(url.Values) string) arrival {
	const base = "/partner-engagements"
	return arrival{drops: []string{"engagement", "step", "record", "source"}, drawer: func(_ context.Context, _ Querier, _ auth.Principal, q url.Values) (string, error) {
		if id := plain(q.Get("engagement")); id != "" {
			if step := q.Get("step"); step == "follow-up" || step == "share" {
				return base + "/" + id + "/" + step, nil
			}
			return base + "/" + id, nil
		}
		if q.Get("record") == "" {
			return "", nil
		}
		kept := url.Values{}
		if id := partner(q); id != "" {
			kept.Set("partner", id)
		}
		if source := plain(q.Get("source")); source != "" {
			kept.Set("source", source)
			kept.Set("kind", "quality_follow_up")
		}
		return join(base+"/new", kept), nil
	}}
}

// Arrival is the drawer a page's address asks to open on top, and the page
// without the parameters that asked for it; empty when it asks for none.
func Arrival(ctx context.Context, db Querier, p auth.Principal, path string, query url.Values) (page, drawer string, err error) {
	clean := strings.TrimSuffix(path, "/")
	found, ok := arrivals[clean]
	if !ok {
		id, isPartner := strings.CutPrefix(clean, "/partners/")
		if !isPartner || plain(id) == "" {
			return "", "", nil
		}
		found = engagement(func(url.Values) string { return id })
	}
	if drawer, err = found.drawer(ctx, db, p, query); drawer == "" || err != nil {
		return "", "", err
	}
	rest := url.Values{}
	for key, values := range query {
		if !slices.Contains(found.drops, key) {
			rest[key] = values
		}
	}
	if clean == dashboard {
		inner, _ := url.ParseQuery(query.Get("pm"))
		inner.Del("open")
		rest.Set("pm", inner.Encode())
	}
	return join(path, rest), drawer, nil
}
