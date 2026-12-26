package oldaddress

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

var clock = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

func same(a, b string) bool {
	x, errX := url.Parse(a)
	y, errY := url.Parse(b)
	return errX == nil && errY == nil && x.Path == y.Path && x.Fragment == y.Fragment && reflect.DeepEqual(x.Query(), y.Query())
}

// The existing application's own answer for every role at every old address
// (python manage.py export_old_addresses).
func TestEveryRoleIsSentWhereTheExistingApplicationSendsIt(t *testing.T) {
	raw, err := os.ReadFile("testdata/redirects.json")
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string]map[string]string{}
	if err := json.Unmarshal(raw, &answers); err != nil {
		t.Fatal(err)
	}
	pages := NewPages(func() time.Time { return clock })
	followed := 0
	for address, byRole := range answers {
		u, _ := url.Parse(address)
		for role, want := range byRole {
			want = strings.Replace(want, "{fy}", schooldirectory.OperationalFY(clock), 1)
			got, served, err := pages.Build(context.Background(), auth.Principal{UserID: "reader", ActiveRole: role}, u.Path, u.Query())
			switch want {
			case "refused":
				if served && !errors.Is(err, pagegate.ErrForbidden) {
					t.Errorf("%s for %s: got %q, %v; the page is not theirs", address, role, got.GetRedirect(), err)
				}
			case "page":
				if served {
					t.Errorf("%s for %s: got %q; it is still a page for them", address, role, got.GetRedirect())
				}
			case "forbidden", "missing":
				// Sent on to the page the form or the record belongs to.
				if err != nil || got.GetRedirect() == "" {
					t.Errorf("%s for %s: got %q, %v; want the page it belongs to", address, role, got.GetRedirect(), err)
				}
			default:
				followed++
				if err != nil || !served || !same(got.GetRedirect(), want) {
					t.Errorf("%s for %s: got %q, %v; want %q", address, role, got.GetRedirect(), err, want)
				}
			}
		}
	}
	if followed < 300 {
		t.Errorf("only %d redirects were compared", followed)
	}
}

// drawnBefore are addresses the existing application draws a page at, so its
// export has no redirect for them; the same reading is another page's here.
var drawnBefore = map[string]bool{"/mfi-portal": true, "/rvp/approvals": true}

// Every address of the table is one the answers cover.
func TestEveryOldAddressIsCompared(t *testing.T) {
	raw, err := os.ReadFile("testdata/redirects.json")
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string]map[string]string{}
	if err := json.Unmarshal(raw, &answers); err != nil {
		t.Fatal(err)
	}
	asked := map[string]bool{}
	for address := range answers {
		path, _, _ := strings.Cut(address, "?")
		asked[strings.TrimSuffix(path, "/")] = true
	}
	for address := range addresses {
		if !asked[address] && !drawnBefore[address] {
			t.Errorf("%s is not in the exported answers", address)
		}
	}
	for _, r := range records {
		found := false
		for address := range asked {
			found = found || r.path.MatchString(address)
		}
		if !found {
			t.Errorf("%s is not in the exported answers", r.path)
		}
	}
}

func TestAnAddressOfTodayIsLeftAlone(t *testing.T) {
	for _, path := range []string{"/", "/todos", "/cluster-oversight/ssa", "/team/coaching", "/accounts/partner-payments/", "/ia/verification/r1/", "/schools/x1"} {
		if to := To(auth.Principal{ActiveRole: "Admin", UserID: "u1"}, path, nil, clock); to != "" {
			t.Errorf("%s leads to %q", path, to)
		}
	}
}

// ruleRow answers the one read an arrival makes.
type ruleRow struct {
	status, item string
	err          error
}

func (r ruleRow) QueryRow(context.Context, string, ...any) pgx.Row { return r }
func (r ruleRow) Scan(to ...any) error {
	if r.err != nil {
		return r.err
	}
	*to[0].(*string), *to[1].(*string) = r.status, r.item
	return nil
}

func TestALinkOpensTheRecordItNames(t *testing.T) {
	lead := auth.Principal{ActiveRole: "Program Lead"}
	admin := auth.Principal{ActiveRole: "Admin"}
	inReview, active := ruleRow{status: "in_review", item: "i1"}, ruleRow{status: "active", item: "i1"}
	for _, c := range []struct {
		name         string
		p            auth.Principal
		db           Querier
		link         string
		page, drawer string
	}{
		{"a record", lead, nil, "/team/coaching?open=c1", "/team/coaching", "/team/coaching/c1"},
		{"the step to take on it", lead, nil, "/team/coaching?open=c1&step=share", "/team/coaching", "/team/coaching/c1/share"},
		{"a step that is not one", lead, nil, "/team/coaching?open=c1&step=delete", "/team/coaching", "/team/coaching/c1"},
		{"a new record with what the link fills in", lead, nil, "/team/coaching?open=new&cceo=s1&kind=one_to_one", "/team/coaching?cceo=s1",
			"/team/coaching/new?cceo=s1&kind=one_to_one"},
		{"a new record for a reader who writes none", admin, nil, "/team/coaching?open=new", "", ""},
		{"the officer's own guidance", auth.Principal{ActiveRole: "CCEO"}, nil, "/priorities?open=g1", "/priorities", "/priorities/guidance/g1/acknowledge"},
		{"the officer's guidance notice", auth.Principal{ActiveRole: "CCEO"}, nil, "/priorities?guidance=g1", "/priorities", "/priorities/guidance/g1/acknowledge"},
		{"a filter is kept", admin, nil, "/ia/learning/?view=findings&open=f1", "/ia/learning/?view=findings", "/ia/learning/findings/f1/"},
		{"a kind and its record", admin, nil, "/ia/school-evidence/?tab=learning&open=learning-r1", "/ia/school-evidence/?tab=learning", "/ia/school-evidence/learning/r1/"},
		{"a rule waiting for its review", admin, inReview, "/ia/framework/?open=rule-r1", "/ia/framework/", "/priorities/ssa-mapping/rules/r1/review"},
		{"a rule in use", admin, active, "/ia/framework/?open=rule-r1", "/ia/framework/", "/priorities/ssa-mapping/i1/history"},
		{"a rule that is gone", admin, ruleRow{err: pgx.ErrNoRows}, "/ia/framework/?open=rule-r1", "", ""},
		{"a quality flag", lead, nil, "/quality-checks?resolve=q1", "/quality-checks", "/quality-checks?resolve=q1"},
		{"a partner's engagement", lead, nil, "/partners/p1?engagement=e1&step=share", "/partners/p1", "/partner-engagements/e1/share"},
		{"an engagement to record", lead, nil, "/partner-oversight/?record=1&source=o1", "/partner-oversight/", "/partner-engagements/new?kind=quality_follow_up&source=o1"},
		{"a completion on the lead's dashboard", lead, nil, "/dashboard?pm=view%3Dexecution%26open%3Da1", "/dashboard?pm=view%3Dexecution", "/pl/review-queue/a1/drawer"},
		{"the queue, which sends a lead to their dashboard", lead, nil, "/pl/review-queue?open=a1", "", ""},
		{"the queue for another reader", admin, nil, "/pl/review-queue?open=a1", "/pl/review-queue", "/pl/review-queue/a1/drawer"},
		{"an id that is a path", lead, nil, "/team/coaching?open=..%2F..%2Fadmin", "", ""},
		{"a page with nothing to open", lead, nil, "/team/coaching?cceo=s1", "", ""},
		{"a page that opens no record", lead, nil, "/todos?open=x1", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, _ := url.Parse(c.link)
			page, drawer, err := Arrival(context.Background(), c.db, c.p, u.Path, u.Query())
			if err != nil || page != c.page || drawer != c.drawer {
				t.Errorf("got %q, %q, %v; want %q, %q", page, drawer, err, c.page, c.drawer)
			}
		})
	}
}
