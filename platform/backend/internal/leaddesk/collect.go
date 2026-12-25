package leaddesk

import (
	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Impact Assessment asks a school's owner to collect its SSA
// (ia_collection_ask_owner_action). It never plans into an officer's or a
// Lead's portfolio: the owner gets the same action a Lead's Send creates, and
// it closes by itself when a confirmed SSA for the year exists.

const (
	worklistPath  = "/ia/dashboard"
	collectList   = "/ia/dashboard/?view=collection"
	notCollecting = "Only Impact Assessment asks a school's owner to collect an SSA."
	noneInCountry = "School not found in your country."
	collectNote   = "Impact Assessment asks for this school's SSA to be collected."
)

// collecting is the school asked about and the user who owns it ("" for
// none).
func collecting(c *desk.Call) (name, owner string, err error) {
	_, name, profile, state, ok, err := iapages.AskSchool(c, c.Q, c.Person, c.Now, c.Args[0])
	if err != nil {
		return "", "", err
	}
	if !ok {
		return "", "", desk.Refuse(noneInCountry)
	}
	if state == "up_to_date" {
		return "", "", desk.Refuse("%s already has a confirmed SSA for FY%s.", name, schooldirectory.OperationalFY(c.Now))
	}
	if profile != "" {
		if _, err := c.One(`SELECT COALESCE(user_id, '') FROM staff_profile WHERE id = $1`, []any{profile}, &owner); err != nil {
			return "", "", err
		}
	}
	if owner == "" {
		owner, err = actionsweep.SchoolOwner(c, c.Q, c.Args[0], nil)
	}
	return name, owner, err
}

func (s *Service) collectDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	name, owner, err := collecting(c)
	if err != nil {
		return nil, err
	}
	who, err := personName(c, owner)
	if err != nil {
		return nil, err
	}
	return desk.Form("Ask the owner to collect", name, "Ask "+firstName(who),
		desk.Line("They are asked to collect this school's SSA. The request closes itself when a confirmed SSA lands."), note("Note")), nil
}

func (s *Service) collect(c *desk.Call) (desk.Answer, error) {
	name, owner, err := collecting(c)
	if err != nil {
		return desk.Answer{}, err
	}
	fy, words := schooldirectory.OperationalFY(c.Now), c.Values.Text("note")
	if words == "" {
		words = collectNote
	}
	sent, err := ask(c, actionsweep.Ask{IssueType: "no_ssa", ConditionKey: "school:" + c.Args[0] + "|issue:no_ssa|fy:" + fy, Severity: "critical",
		Detail: "Current verified SSA is required before intervention performance can be determined.", SchoolID: c.Args[0], FY: fy, Recipient: owner, Note: words})
	if err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Asked " + sent.RecipientName + " to collect the SSA for " + name + ". The request closes itself when a confirmed SSA lands.",
		Redirect: collectList}, nil
}
