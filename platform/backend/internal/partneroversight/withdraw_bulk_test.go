package partneroversight

import (
	"errors"
	"strconv"
	"testing"
)

func TestTheTickedIDsAreCleanedAsTheBulkWithdrawalCleansThem(t *testing.T) {
	ids, err := cleanIDs([]string{" b ", "a", "b", ""})
	if err != nil || len(ids) != 2 || ids[0] != "b" || ids[1] != "a" {
		t.Fatalf("%v %v", ids, err)
	}
	var refusal *SendError
	if _, err := cleanIDs([]string{" ", ""}); !errors.As(err, &refusal) || refusal.Message != "Tick the schools to withdraw first." {
		t.Fatalf("no ticks: %v", err)
	}
	many := make([]string, 101)
	for i := range many {
		many[i] = "id" + strconv.Itoa(i)
	}
	if _, err := cleanIDs(many); !errors.As(err, &refusal) || refusal.Message != "Withdraw at most 100 schools at a time." {
		t.Fatalf("too many: %v", err)
	}
}

func TestARowReadsAsTheFeedReadsItsParts(t *testing.T) {
	for _, c := range []struct {
		label, value string
		adjacent     bool
		want         string
	}{
		{"Planned cost on this work", "UGX 40,000", true, "Planned cost on this work · UGX 40,000"},
		{"Unknown school", "Not included", false, "Unknown school Not included"},
		{"That assignment is not in your team.", "", false, "That assignment is not in your team."},
		{"Total", "40,000", true, "Total40,000"},
	} {
		if got := rowText(c.label, c.value, c.adjacent); got != c.want {
			t.Errorf("%q %q: %q, want %q", c.label, c.value, got, c.want)
		}
	}
}

func TestTheBulkAnswerSaysWhatHappenedToEverySchool(t *testing.T) {
	msg, moved, _ := bulkMessage([]bulkOutcome{{"A", "withdrawn", "x"}, {"B", "requested", ""}, {"", "skipped", "Gone."}})
	if !moved || msg != "Withdrew 1 school, sent 1 to your Program Lead for a decision, 1 not withdrawn. Not withdrawn: a school (Gone.)" {
		t.Fatalf("%v %q", moved, msg)
	}
	msg, moved, _ = bulkMessage([]bulkOutcome{{"A", "skipped", "Too short."}})
	if moved || msg != "1 not withdrawn. Not withdrawn: A (Too short.) A — Too short." {
		t.Fatalf("%v %q", moved, msg)
	}
}
