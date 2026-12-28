package programlead

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Home answers four questions in order: what needs me, how the region stands,
// how each country stands, and what I do today.

const (
	issuesPage   = Root + "/issues"
	schedulePage = regional.Root + "/meetings/plan"
	// issuesShown is how many issues Home names before the rest are a link.
	issuesShown = 7
)

// matter is one thing that needs the reader: what, where, why, who answers
// for it, what to do and by when.
type matter struct {
	key     string // what a follow-up raised from it is about
	country string
	grave   bool
	rank    int // the order of kinds of the same gravity
	size    int
	title   string
	why     string
	who     string
	do      string
	by      time.Time
	// sent is the follow-up already open about it.
	sent    *follow
	actions []*screensv1.PageAction
}

// handled is whether somebody already has it and still has time to answer.
func (m matter) handled() bool {
	return m.sent != nil && !m.sent.late() && m.sent.Status != "submitted"
}

// gapsRaised pair each kind of issue with its place among those of the same
// gravity.
var matterRank = map[string]int{"answer": 0, "late": 1, "execution": 2, "planning": 3, "priority": 4, "package": 5, "ssa": 6, "review": 7, "data": 8}

// matters are what needs the reader now, worst first.
func (v *view) matters(t *tables, goals map[string]achieved) ([]matter, error) {
	sent, err := v.follows(v.ctx, `f.root_id IS NULL AND f.country_id::text = ANY($1) AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.due_date, x.id LIMIT 500`, idsOf(v.countries))
	if err != nil {
		return nil, err
	}
	_, rows := v.nations(t)
	of := map[string]*tally{}
	for _, x := range rows {
		of[x.Key] = x
	}
	out := []matter{}
	for _, p := range v.countries {
		if !v.covers(p.ID) {
			continue
		}
		out = append(out, v.mattersOf(p, of[p.ID], goals[p.ID].Pct, sent)...)
	}
	missed, err := readReviews(v.ctx, v.s.db, `w.country_id::text = ANY($1) AND w.status IN ('planned', 'scheduled') AND w.held_on < $2::date ORDER BY w.held_on, w.id LIMIT 50`, idsOf(v.countries), v.today)
	if err != nil {
		return nil, err
	}
	for _, w := range missed {
		out = append(out, matter{key: "review", country: w.Country, size: int(v.today.Sub(w.Held).Hours() / 24), title: "The country review of " + v.nameOf(w.Country) + " was not held", why: "It was planned for " + dayWords(w.Held) + ".", who: v.p.Name, do: "Hold it or choose a new day",
			by: v.today.AddDate(0, 0, 7), actions: []*screensv1.PageAction{opens("Open the review", reviewPage+"/"+w.ID)}})
	}
	for i := range out {
		out[i].rank = matterRank[out[i].key]
	}
	slices.SortStableFunc(out, func(a, b matter) int {
		flag := func(x bool) int {
			if x {
				return 0
			}
			return 1
		}
		return cmp.Or(flag(!a.handled())-flag(!b.handled()), flag(a.grave)-flag(b.grave), a.rank-b.rank, b.size-a.size)
	})
	return out, nil
}

// mattersOf are one country's.
func (v *view) mattersOf(p place, x *tally, goal *float64, sent []*follow) []matter {
	out := []matter{}
	director, holder := "", ""
	for _, a := range v.holdersOf(p.Region.ID, p.ID, orgstructure.CD) {
		director, holder = a.Name+", Country Director", a.UserID
		break
	}
	kept, apart := v.awayAt(p.ID)
	director = firstWords(director, map[bool]string{true: "the Country Director of " + p.Name, false: "no Country Director is in post"}[apart])
	add := func(m matter) {
		m.country, m.who = p.ID, firstWords(m.who, director)
		m.by = v.today.AddDate(0, 0, map[bool]int{true: 7, false: 14}[m.grave])
		if i := slices.IndexFunc(sent, func(f *follow) bool { return f.Country == p.ID && f.Issue == m.key }); i >= 0 {
			m.sent = sent[i]
			m.actions = append([]*screensv1.PageAction{opens("Open follow-up", followPage+"/"+m.sent.ID)}, m.actions...)
		} else if apart || holder == "" {
			// Its people are in another copy: a call reaches them.
			m.actions = append([]*screensv1.PageAction{desk.Button("Schedule a call", callAbout(p, m), true)}, m.actions...)
		} else {
			m.actions = append([]*screensv1.PageAction{v.raise("Follow up", subject{Kind: "country", ID: p.ID}, m.key)}, m.actions...)
		}
		out = append(out, m)
	}
	list := func(gap, figure string) []*screensv1.PageAction {
		if apart {
			return []*screensv1.PageAction{opens("See the totals", v.at(countriesPage+"/"+strings.ToLower(p.Code), "country", ""))}
		}
		if gap != "" {
			return []*screensv1.PageAction{opens("See the list", v.at(Root+"/gaps/"+gap, "country", p.Code))}
		}
		return []*screensv1.PageAction{opens("See who", v.at(figuresPage+"/"+figure, "country", p.Code, "by", "lead"))}
	}
	var answered, late []*follow
	for _, f := range sent {
		if f.Country != p.ID {
			continue
		}
		if f.Status == "submitted" {
			answered = append(answered, f)
		} else if f.late() {
			late = append(late, f)
		}
	}
	if n := len(answered); n > 0 {
		out = append(out, matter{key: "answer", country: p.ID, grave: true, size: n, title: p.Name + " answered " + regional.Plural(n, "follow-up", "follow-ups"), why: "Oldest: " + answered[0].Title + ".", who: v.p.Name, do: "Accept it or send it back", by: v.today.AddDate(0, 0, 3),
			actions: []*screensv1.PageAction{opens("Decide", v.oneOr(answered, "submitted", p))}})
	}
	if n := len(late); n > 0 {
		out = append(out, matter{key: "late", country: p.ID, grave: true, size: n, title: regional.Plural(n, "follow-up", "follow-ups") + " to " + p.Name + map[bool]string{true: " is late", false: " are late"}[n == 1], why: "Oldest: " + late[0].Title + ", due " + dayWords(late[0].Due) + ".", who: late[0].AssigneeName, do: "Remind them, or take it to the Regional Vice President", by: v.today.AddDate(0, 0, 3),
			actions: []*screensv1.PageAction{opens("Open", v.oneOr(late, "overdue", p))}})
	}
	if apart && x == nil {
		add(matter{key: "data", title: "No figures from " + p.Name, why: kept.state(v.now) + ". It is left out of every total.", do: "Ask when its first figures will come"})
		return out
	}
	if x == nil {
		return out
	}
	if c := x.completion(); c != nil && *c < fair {
		add(matter{key: "execution", grave: *c < low, size: x.Due - x.DueDone, title: p.Name + " has done " + regional.Percent(c) + " of the work due", why: regional.Of(x.DueDone, x.Due) + " activities done; " + regional.Count(x.Overdue) + " are past their day.", do: "Agree new days for the late work", actions: list("", "execution")})
	}
	if due := x.NoVisit + x.WithVisit; x.NoVisit > 0 && due > 0 {
		c := x.coverage()
		if part := *regional.ShareOf(x.NoVisit, due); part >= 100-fair || c != nil && *c < fair {
			add(matter{key: "planning", grave: part >= low || c != nil && *c < low, size: x.NoVisit, title: regional.Plural(x.NoVisit, "school has", "schools have") + " no visit planned in " + p.Name, why: "Of " + regional.Count(due) + " schools due a visit this year. " + regional.Of(x.Covered, x.Demand) + " visits are planned.", do: "Agree who plans these visits, and by when", actions: list("no-visit", "planning")})
		}
	}
	if goal != nil && *goal < fair {
		add(matter{key: "priority", grave: *goal < low, size: int(100 - *goal), title: p.Name + " is at " + regional.Percent(goal) + " of its priorities", why: "Verified results against its approved targets.", do: "Agree what will bring the furthest one back", actions: []*screensv1.PageAction{opens("See the priorities", v.at(countriesPage+"/"+strings.ToLower(p.Code), "tab", "priorities", "country", ""))}})
	}
	if c := regional.ShareOf(x.OnPace, x.Core); c != nil && *c < fair {
		add(matter{key: "package", grave: *c < low, size: x.Core - x.OnPace, title: regional.Plural(x.Core-x.OnPace, "core school is", "core schools are") + " behind in " + p.Name, why: regional.Of(x.OnPace, x.Core) + " have had the visits and training the year asks for by now.", do: "Plan the missing visits and training", actions: list("", "core")})
	}
	if c := x.change(); c != nil && *c < 0 {
		add(matter{key: "ssa", size: x.Declined, title: "SSA fell by " + strings.TrimLeft(signed(c), "-−") + " in " + p.Name, why: regional.Plural(x.Declined, "school", "schools") + " fell and " + regional.Count(x.Improved) + " improved, of " + regional.Count(x.Compared) + " compared.", do: "Find what the falling schools share, and plan support", actions: list("", "ssa")})
	}
	if apart && kept.sent != nil && v.now.Sub(*kept.sent) > 24*time.Hour {
		add(matter{key: "data", title: p.Name + " has sent no figures since " + kept.sentWords(v.now), why: "What is shown for it is from then.", do: "Ask what stopped them"})
	}
	return out
}

// oneOr is the one follow-up, or the list when there are more.
func (v *view) oneOr(list []*follow, state string, p place) string {
	if len(list) == 1 {
		return followPage + "/" + list[0].ID
	}
	return v.at(followPage, "state", state, "country", p.Code)
}

func firstWords(list ...string) string {
	for _, x := range list {
		if x != "" {
			return x
		}
	}
	return ""
}

func opens(label, href string) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "button", Label: label, Enabled: true, Href: href}
}

// callWith is the call from a country's row, about the first of its figures
// that is behind.
func (v *view) callWith(p place, x *tally, goal *float64) *screensv1.PageAction {
	list := v.mattersOf(p, x, goal, nil)
	if len(list) == 0 {
		return desk.Button("Schedule a call", schedulePage+"?kind=meeting&country="+p.ID, false)
	}
	m := slices.MinFunc(list, func(a, b matter) int { return matterRank[a.key] - matterRank[b.key] })
	return desk.Button("Schedule a call", callAbout(p, m), false)
}

// callAbout schedules a meeting with a country, its agenda filled from the
// issue.
func callAbout(p place, m matter) string {
	title := "Call with " + p.Name + ": " + lower1(m.title)
	if strings.Contains(m.title, p.Name) {
		title = "Call: " + m.title
	}
	q := url.Values{"kind": {"meeting"}, "country": {p.ID}, "title": {short(title, 200)}, "purpose": {m.title + ". " + m.why}, "agenda": {"1. " + m.title + "\n2. " + m.do + "\n3. Who does what, and by when"}}
	return schedulePage + "?" + q.Encode()
}

// item draws an issue as Home and the whole list show it.
func (v *view) item(m matter) *screensv1.PageListItem {
	tone, badge := "caution", &screensv1.PageBadge{Text: "Watch", Tone: "warning"}
	if m.grave {
		tone, badge = "alert", &screensv1.PageBadge{Text: "Act now", Tone: "danger"}
	}
	lines := []string{m.why}
	if m.sent != nil {
		state, _ := m.sent.state()
		if m.handled() {
			tone, badge = "info", &screensv1.PageBadge{Text: "Being followed up", Tone: "info"}
		}
		lines = append(lines, "Follow-up "+lower1(state)+" with "+m.sent.AssigneeName+", due "+dayWords(m.sent.Due))
	} else {
		lines = append(lines, "Responsible: "+m.who, m.do+", by "+dayWords(m.by))
	}
	return &screensv1.PageListItem{Title: m.title, Lines: lines, Tone: tone, Badges: []*screensv1.PageBadge{badge}, Actions: m.actions}
}

// attention is the first block of Home.
func (v *view) attention(list []matter) []*screensv1.PageBlock {
	out := &screensv1.PageList{Title: "Needs my attention", Empty: "Nothing needs you now. Every country is on track, and no follow-up is late."}
	for _, m := range list[:min(len(list), issuesShown)] {
		out.Items = append(out.Items, v.item(m))
	}
	if n := len(list); n > 0 {
		out.Count = whole(n)
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_List{List: out}}}
	if len(list) > issuesShown {
		blocks = append(blocks, panel("", "", &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: "See all " + whole(len(list)) + " issues", Href: v.at(issuesPage)}}}}}))
	}
	return blocks
}

// issueList is every issue, by country when one is chosen.
func (v *view) issueList(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) > 0 {
		return nil, pagegate.ErrNotAvailable
	}
	t, err := v.read()
	if err != nil {
		return nil, err
	}
	goals, err := v.priorities()
	if err != nil {
		return nil, err
	}
	list, err := v.matters(t, goals)
	if err != nil {
		return nil, err
	}
	h := v.header("Issues", "Everything that needs you, worst first. What is already being followed up comes last.")
	h.BackLabel, h.BackHref = "Home", "/dashboard"
	out := &screensv1.PageList{Title: "Issues", Count: whole(len(list)), Empty: "Nothing needs you now."}
	for _, m := range list {
		out.Items = append(out.Items, v.item(m))
	}
	advice, err := v.adviceNow()
	if err != nil {
		return nil, err
	}
	return answer(h, v.filters(), &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: out}}, advice), nil
}

// myDay is what the reader does today: their meetings, and what is theirs to
// write or hold by today.
func (v *view) myDay() (*screensv1.PageBlock, error) {
	out := &screensv1.PageList{Title: "My day", Subtitle: v.today.Format("Monday 2 January"), Empty: "Nothing is planned for today."}
	type meeting struct {
		ID, Title, Link string
		Starts          time.Time
		Minutes         int
		Started         *time.Time
	}
	list, err := collect[meeting](v.ctx, v.s.db, "reading today's meetings", `SELECT id::text, title, join_link, starts_at, minutes, started_at FROM org_structure.online_session WHERE owner_user_id = $1 AND status = 'planned' AND origin = '' AND starts_at >= $2 AND starts_at < $3 ORDER BY starts_at, id LIMIT 20`,
		v.p.UserID, startOf(v.now).AddDate(0, 0, -14), startOf(v.now).AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	for _, m := range list {
		at := regional.Root + "/meetings/" + m.ID
		starts, ends := m.Starts.In(zone), m.Starts.Add(time.Duration(m.Minutes)*time.Minute)
		x := &screensv1.PageListItem{Title: m.Title, Href: at, Tone: "brand", Lines: []string{starts.Format("15:04") + " to " + ends.In(zone).Format("15:04")}}
		switch {
		case m.Started != nil || ends.Before(v.now):
			if starts.Before(startOf(v.now)) {
				x.Lines[0] = "Held " + dayWords(starts) + ", not completed yet"
				x.Tone = "caution"
			}
			x.Actions = append(x.Actions, desk.Button("Complete", at+"/complete", true))
		default:
			x.Actions = append(x.Actions, desk.Button("Start", at+"/start", true))
		}
		out.Items = append(out.Items, x)
	}
	asks, err := v.s.Waiting(v.ctx, v.p)
	if err != nil {
		return nil, err
	}
	for _, a := range asks {
		x := &screensv1.PageListItem{Title: a.Title, Lines: []string{a.About}, Tone: "info", Actions: []*screensv1.PageAction{opens(a.Label, a.Page)}}
		if a.Due != nil {
			if a.Key == "review" && a.Due.Before(v.today) {
				continue // Named above as an issue.
			}
			x.Lines[0] += ", due " + dayWords(*a.Due)
			if a.Due.Before(v.today) {
				x.Tone = "caution"
			}
		}
		out.Items = append(out.Items, x)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: out}}, nil
}

// startOf is the start of the day of a moment, where Edify's clock is.
func startOf(at time.Time) time.Time {
	y, m, d := at.In(zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, zone)
}

// home is the page itself.
func (v *view) home(t *tables, goals map[string]achieved) ([]*screensv1.PageBlock, error) {
	list, err := v.matters(t, goals)
	if err != nil {
		return nil, err
	}
	day, err := v.myDay()
	if err != nil {
		return nil, err
	}
	all, _ := v.nations(t)
	out := v.attention(list)
	out = append(out, v.strip(all, goals), v.countryTable(t, goals), day)
	if v.query.Get("fy") != "" || v.query.Get("country") != "" {
		out = append([]*screensv1.PageBlock{v.filters()}, out...)
	}
	return out, nil
}
