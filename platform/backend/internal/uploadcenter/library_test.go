package uploadcenter

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestAHeartbeatIsCreditedNoMoreThanItsInterval(t *testing.T) {
	for _, c := range []struct {
		claimed int
		elapsed time.Duration
		want    int
	}{{15, 15 * time.Second, 15}, {9999, 100 * time.Second, 20}, {9999, 3 * time.Second, 5}, {-4, time.Minute, 0}, {5, -10 * time.Second, 0}} {
		if got := credited(c.claimed, c.elapsed); got != c.want {
			t.Errorf("%d claimed over %s: %d, want %d", c.claimed, c.elapsed, got, c.want)
		}
	}
}

func TestAnAudienceIsWhoeverOneRuleNames(t *testing.T) {
	today := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	tomorrow := today.AddDate(0, 0, 1)
	r := reader{userID: "u1", role: "PartnerAdmin", country: "Uganda", partners: []string{"p1"}}
	for name, c := range map[string]struct {
		rules []rule
		want  bool
	}{
		"nobody without a rule":     {nil, false},
		"everyone":                  {[]rule{{}}, true},
		"every field must hold":     {[]rule{{role: "PartnerAdmin", country: "Kenya"}}, false},
		"any rule is enough":        {[]rule{{country: "Kenya"}, {user: "u1"}}, true},
		"their organisation":        {[]rule{{partner: "p1"}}, true},
		"another organisation":      {[]rule{{partner: "p2"}}, false},
		"a project holds nobody":    {[]rule{{project: "x"}}, false},
		"not before it takes force": {[]rule{{from: &tomorrow}}, false},
	} {
		if got := matches(c.rules, r, today); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestAPictureBecomesOnePage(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 40, 30))); err != nil {
		t.Fatal(err)
	}
	pdf, err := pictureToPDF(picture.Bytes())
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) || !strings.Contains(string(pdf), "/MediaBox [0 0 40 30]") {
		t.Fatalf("%v: %.60s", err, pdf)
	}
	if n := pageCount(pdf); n == nil {
		t.Fatal("the page was not counted")
	}
	if _, err := pictureToPDF([]byte("not a picture")); err == nil {
		t.Fatal("words were read as a picture")
	}
}

func TestADocumentWithoutEverythingItNeedsIsNotPublished(t *testing.T) {
	day := time.Now()
	a := asset{title: "T", description: "D", owner: "u", rules: []rule{{}}, mandatory: true, statement: "I agree", reason: "Why", minutes: 1}
	v := version{uri: "x.pdf", effective: &day, decision: "approved", scan: "skipped"}
	if err := publishable(a, v); err != nil {
		t.Fatal(err)
	}
	v.scan = "infected"
	if err := publishable(a, v); err == nil || !strings.Contains(err.Error(), "malware") {
		t.Fatalf("an infected file: %v", err)
	}
	if err := publishable(asset{mandatory: true}, version{}); err == nil || err.Error() != "Cannot publish — still missing: title, description, owner, audience, file, effective date, review decision, agreement wording, reason acknowledgement is required, required active reading time" {
		t.Fatalf("an empty document: %v", err)
	}
}
