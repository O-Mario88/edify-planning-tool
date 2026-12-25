package activities

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
)

// _one_at_a_time: a pair is changed once and stands or falls together, a
// refusal stays on its own unit, and a failure is said without its cause.
func TestEachUnitIsChangedOnItsOwn(t *testing.T) {
	s := &Service{logger: slog.New(slog.DiscardHandler)}
	pick := func(id, refusal string, unit ...string) mixedPick {
		return mixedPick{GroupPick: GroupPick{ActivityID: id, Title: id, Refusal: refusal}, unit: unit}
	}
	picks := []mixedPick{
		pick("training", "", "training", "visit"), pick("visit", "", "training", "visit"),
		pick("held", groupAlreadyOff, "held"), pick("refused", "", "refused"),
		pick("elsewhere", "", "elsewhere"), pick("broken", "", "broken"),
	}
	asked := []string{}
	answer := s.eachUnit(context.Background(), picks, func(unit []string) error {
		asked = append(asked, unit[0])
		switch unit[0] {
		case "refused":
			return refuse("Not today.")
		case "elsewhere":
			return handOn("half of a pair")
		case "broken":
			return errors.New("the database went away")
		}
		return nil
	})
	if want := []string{"training", "refused", "elsewhere", "broken"}; !slices.Equal(asked, want) {
		t.Errorf("changed %v, want %v", asked, want)
	}
	if len(answer.Done) != 2 || answer.Done[0].ActivityID != "training" || answer.Done[1].ActivityID != "visit" {
		t.Errorf("done %+v, want the pair", answer.Done)
	}
	left := map[string]string{}
	for _, p := range answer.Refused {
		left[p.ActivityID] = p.Refusal
	}
	for id, want := range map[string]string{"held": groupAlreadyOff, "refused": "Not today.",
		"elsewhere": groupOnItsOwn, "broken": groupUnexpected} {
		if left[id] != want {
			t.Errorf("%s left with %q, want %q", id, left[id], want)
		}
	}
}
