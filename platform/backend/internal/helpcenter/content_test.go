package helpcenter

import (
	"reflect"
	"testing"
)

func TestTheEditorsWordsAreTheArticlesSections(t *testing.T) {
	article := []Section{
		{Heading: "Before you begin", Body: "Open the school.\n\nCheck its year.", Items: []string{"Its School ID", "Its cluster"}},
		{Heading: "Then", Items: []string{}},
	}
	back, err := Read(Words(article))
	if err != nil || !reflect.DeepEqual(back, article) {
		t.Fatalf("read back %#v, %v", back, err)
	}
	json, err := Read(`[{"heading": "One", "body": "Two"}]`)
	if err != nil || json[0].Heading != "One" || json[0].Body != "Two" {
		t.Fatalf("the existing form reads %#v, %v", json, err)
	}
	for _, words := range []string{"", "  \n", "No heading yet", "# \nWords", "[1, 2]", "[]"} {
		if got, err := Read(words); err == nil {
			t.Errorf("%q was read as %#v", words, got)
		}
	}
}

func TestAPathIsThePageItsPatternNames(t *testing.T) {
	for path, want := range map[string]string{
		"/schools": "schools", "/schools/?q=1": "schools", "/my-plan/abc": "my-plan/<str:activity_id>", "/nowhere/at/all": "nowhere/at/all",
	} {
		if got, _ := RouteOf(path); got != want {
			t.Errorf("%s is %q, not %q", path, got, want)
		}
	}
	if _, article := RouteOf("/my-plan"); article != "feature-my-plan" {
		t.Errorf("My Plan is explained by %q", article)
	}
}

func TestEveryStateHasItsWordsAndSteps(t *testing.T) {
	for state, moves := range steps {
		for _, m := range moves {
			if stateNames[m.To][0] == "" {
				t.Errorf("%s leads from %s to an unnamed state", m.Action, state)
			}
		}
	}
	if _, ok := StepOf(Draft, "publish"); ok {
		t.Error("a draft was published without its reviews")
	}
}
