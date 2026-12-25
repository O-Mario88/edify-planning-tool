package formdesk

import (
	"slices"
	"testing"
)

func labelsOf(b *brief) (actions, links []string) {
	page, _ := b.page("Grace A.")
	for _, a := range page.GetHeader().GetActions() {
		actions = append(actions, a.GetLabel()+" "+a.GetHref())
	}
	for _, block := range page.GetBlocks() {
		for _, item := range block.GetPanel().GetItems() {
			for _, l := range item.GetLinks().GetLinks() {
				links = append(links, l.GetText()+" "+l.GetHref())
			}
		}
	}
	return actions, links
}

func TestTheWorkroomOffersWhatTheActivitysStateAllows(t *testing.T) {
	const form, upload = "View Uploaded Visit Form /api/evidence/activity/a1/form", "/activities/a1/evidence"
	for _, c := range []struct {
		status         string
		kinds          []string
		actions, links []string
	}{
		{"partner_scheduled", nil, []string{"Start Activity /partner/activities/a1/start"}, nil},
		{"in_progress", nil, []string{"Submit Evidence to IA /partner/activities/a1/submit"}, []string{"Upload Visit Form " + upload}},
		{"returned_by_ia", []string{"visit_form"}, []string{"Submit Evidence to IA /partner/activities/a1/submit"},
			[]string{form, "Add Another Page " + upload}},
		{"awaiting_ia_verification", []string{"visit_form"}, nil, []string{form}},
		{"ia_verified", []string{"visit_form"}, nil, []string{form}},
	} {
		t.Run(c.status, func(t *testing.T) {
			actions, links := labelsOf(&brief{id: "a1", kind: "school_visit", status: c.status, kinds: c.kinds})
			if !slices.Equal(actions, c.actions) || !slices.Equal(links, c.links) {
				t.Errorf("actions %q links %q, want %q and %q", actions, links, c.actions, c.links)
			}
		})
	}
}
