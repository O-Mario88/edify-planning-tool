package costsettings

import (
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
	"net/url"
	"reflect"
	"strconv"
	"testing"
)

func strp(s string) *string { return &s }

func TestTheCardAnswersARenamedKeyAndKeepsOnlyCanonicalAndLinkedRates(t *testing.T) {
	card := priceCard([]rate{
		{key: "primary_lunch_per_day", label: "Old lunch", unitCost: 9},
		{key: "primary_transport_per_day", label: "Transport", unitCost: 10},
		{key: "activity:x:snacks", label: "Snacks", unitCost: 3, itemID: strp("item1")},
	})
	if card.Rates["lunch_per_day"] != 9 || card.Rates["primary_transport_per_day"] != 10 || card.Rates["activity:x:snacks"] != 3 {
		t.Fatalf("rates %v", card.Rates)
	}
	if _, kept := card.Rates["primary_lunch_per_day"]; kept {
		t.Fatal("the renamed key itself is priced")
	}
	keys := []string{}
	for _, r := range card.Order {
		keys = append(keys, r.Key)
	}
	// The renamed row answers last, after the rows read in the card's order.
	if want := []string{"primary_transport_per_day", "activity:x:snacks", "primary_lunch_per_day"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("order %v, want %v", keys, want)
	}
}

func TestCoverageListsALinkedCostAndHandsOnAnUnknownProfile(t *testing.T) {
	card := pricing.Resolve([]pricing.Setting{
		{Key: "primary_transport_per_day", UnitCost: 1}, {Key: "lunch_per_day", UnitCost: 1},
		{Key: "activity:x:snacks", Label: "Snacks", UnitCost: 5, ItemID: strp("item1")},
	})
	rows := coverageOf([]item{{
		id: "item1", name: "Visit", workflowKind: "school_visit", profile: "STAFF_SCHOOL_VISIT",
		activityType: "school_visit", delivery: "school_visit", hasPrimary: true,
	}}, card)
	if len(rows) != 1 {
		t.Fatalf("rows %v", rows)
	}
	got := rows[0]
	if got.profile != "Staff School Visit" || got.intervention != "None" || !got.ready {
		t.Fatalf("row %+v", got)
	}
	if want := []string{"Transport Primary District", "Lunch", "Snacks"}; !reflect.DeepEqual(got.components, want) {
		t.Fatalf("components %v, want %v", got.components, want)
	}
	unready := coverageOf([]item{{id: "i2", workflowKind: "school_visit", profile: "ONETEST"}}, pricing.Resolve([]pricing.Setting{{Key: "lunch_per_day", UnitCost: 1}}))
	if unready[0].ready || unready[0].intervention != "Administrative / inherited" {
		t.Fatalf("an activity missing its transport: %+v", unready[0])
	}
	v := view{coverage: unready, card: catalogue{kind: "operational", fy: "2027", version: 1}, rates: []rate{{key: "lunch_per_day", label: "Lunch"}}, fy: "2027"}
	blocks := v.blocks()
	last := blocks[len(blocks)-1].GetTable().GetRows()[0].GetCells()
	if last[5].GetText() != "Needs rate setup" {
		t.Fatalf("status %q", last[5].GetText())
	}
	if odd := coverageOf([]item{{id: "i", profile: "NO_SUCH_PROFILE"}}, card); len(odd) != 1 || odd[0].ready {
		t.Fatal("an activity of an unknown profile must be listed as needing rates")
	}
}

func TestARegisterOfManyPagesIsStillDrawn(t *testing.T) {
	v := view{card: catalogue{kind: "operational", fy: "2027", version: 1}, fy: "2027",
		query: url.Values{"fy": {"2027"}, coveragePageParam: {"9"}}}
	for i := range 9*rules.TablePageSize + 3 {
		v.coverage = append(v.coverage, covered{name: strconv.Itoa(i)})
	}
	blocks := v.blocks()
	last := blocks[len(blocks)-1].GetTable()
	if len(last.GetRows()) != rules.TablePageSize || last.GetRows()[0].GetCells()[0].GetText() != strconv.Itoa(8*rules.TablePageSize) ||
		len(last.GetPager().GetPages()) == 0 {
		t.Fatalf("page nine: %d rows, pager %v", len(last.GetRows()), last.GetPager())
	}
}

func TestTheTextHelpersAreTheTemplatesFilters(t *testing.T) {
	n := int64(1234567)
	if currency(&n) != "1,234,567" || currency(nil) != "0" {
		t.Fatal("currency")
	}
	if pyTitle("tot training") != "Tot Training" || pyTitle("submitted") != "Submitted" || pyTitle("a1b") != "A1B" {
		t.Fatalf("title %q %q", pyTitle("tot training"), pyTitle("a1b"))
	}
}

func TestEveryDoorIsOpenedOnlyByTheRolesThatMayOpenIt(t *testing.T) {
	if !mayOpen("CountryDirector", SettingsPath) || mayOpen("CountryDirector", IntelligencePath) {
		t.Fatal("the Country Director's doors")
	}
	if mayOpen("CCEO", SettingsPath) || mayOpen("CCEO", IntelligencePath) {
		t.Fatal("a CCEO opens a cost door")
	}
	if !rules.Roles["CountryDirector"].Manage || rules.Roles["Admin"].Manage {
		t.Fatal("who manages the rates")
	}
}
