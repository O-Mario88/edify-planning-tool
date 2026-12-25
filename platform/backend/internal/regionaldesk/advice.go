package regionaldesk

import (
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

const advicePage = root + "/recommendations"

func adviceRoutes() []desk.Route {
	return []desk.Route{
		{Path: advicePage + "/new", Drawer: adviceForm, Save: saveAdvice},
		{Path: advicePage + "/" + id + "/answer", Drawer: answerForm, Save: saveAnswer},
	}
}

var adviceKinds = desk.Choices{{"recommendation", "Recommendation"}, {"challenge", "Challenge"}, {"risk", "Risk"}, {"achievement", "Achievement"}}

func adviceForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, r, err := region(c, orgstructure.Recommend)
	if err != nil {
		return nil, err
	}
	list := a.Countries(r.ID, orgstructure.Recommend)
	at := ""
	for _, x := range list {
		if x.Code == strings.ToUpper(c.Query.Get("country")) {
			at = x.ID
		}
	}
	return desk.Form("Add recommendation", "It goes to the Regional Vice President.", "Send", desk.Select("kind", "Kind", "recommendation", true, adviceKinds.Options("")), desk.Input("text", "title", "Subject", "", true),
		desk.Area("body", "Details", "", true, 4000, "What you see, why it matters and what you propose"), desk.Select("country", "Country", at, false, countryChoices(list).Options("Not about one country"))), nil
}

func saveAdvice(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, r, err := region(c, orgstructure.Recommend)
	if err != nil {
		return none, err
	}
	kind := c.Values.Text("kind")
	if !adviceKinds.Has(kind) {
		return none, desk.Refuse("Choose the kind.")
	}
	title, err := must(c, "title", "Give a subject.", 200)
	if err != nil {
		return none, err
	}
	body, err := must(c, "body", "Write the details.", 4000)
	if err != nil {
		return none, err
	}
	country := c.Values.Text("country")
	if country != "" && !countryChoices(a.Countries(r.ID, orgstructure.Recommend)).Has(country) {
		return none, desk.Refuse("Choose a country in your scope.")
	}
	position := "delegate"
	if at, ok := a.Position(r.ID); ok {
		position = at.Position.Key
	}
	var made string
	if _, err := c.One(`INSERT INTO org_structure.recommendation (region_id, country_id, author_user_id, position_key, fy, kind, title, body, created_at) VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
		[]any{r.ID, country, c.Person.UserID, position, fy(c), kind, title, body, c.Now}, &made); err != nil {
		return none, err
	}
	if v, ok := a.Structure.VicePresident(r.ID); ok && v.UserID != c.Person.UserID {
		if err := c.Trigger(desk.Notice{Event: "regional_advice.sent", Category: "decision", Priority: "normal", Title: adviceKinds.Label(kind) + " from a direct report", Body: title, Kind: "regional_advice", ID: c.Person.UserID, Sender: c.Person.UserID}, v.UserID); err != nil {
			return none, err
		}
	}
	return desk.Answer{Message: "Sent to the Regional Vice President."}, c.Audit("regional_advice.sent", "RegionalAdvice", made, map[string]any{"kind": kind, "title": title, "region": r.Name})
}

type advice struct{ Region, Author, Kind, Title, Body string }

func open(c *desk.Call, lock bool) (advice, error) {
	var x advice
	sql := `SELECT region_id::text, author_user_id, kind, title, body FROM org_structure.recommendation WHERE id::text = $1 AND status = 'open'`
	if lock {
		sql += ` FOR UPDATE`
	}
	found, err := c.One(sql, []any{c.Args[0]}, &x.Region, &x.Author, &x.Kind, &x.Title, &x.Body)
	if err != nil {
		return x, err
	}
	a, err := access(c)
	if err != nil {
		return x, err
	}
	if !found || !a.Leads(x.Region) {
		return x, desk.Refuse("This is not waiting for you.")
	}
	return x, nil
}

var answers = desk.Choices{{"accepted", "Accept"}, {"noted", "Note"}, {"declined", "Decline"}, {"done", "Done"}}

func answerForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := open(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Answer", x.Title, "Send answer", desk.Line(x.Body), desk.Select("answer", "Answer", "", true, answers.Options("Choose an answer")), desk.Area("response", "Comment", "", false, 2000, "Needed when you decline")), nil
}

func saveAnswer(c *desk.Call) (desk.Answer, error) {
	x, err := open(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	answer, response := c.Values.Text("answer"), cut(c.Values.Text("response"), 2000)
	if !answers.Has(answer) {
		return desk.Answer{}, desk.Refuse("Choose an answer.")
	}
	if answer == "declined" && response == "" {
		return desk.Answer{}, desk.Refuse("Say why you decline.")
	}
	if _, err := c.Exec(`UPDATE org_structure.recommendation SET status = $2, response = $3, responded_by = $4, responded_at = $5 WHERE id::text = $1`, c.Args[0], answer, response, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	words := map[string]string{"accepted": "accepted", "noted": "noted", "declined": "declined", "done": "marked done"}[answer]
	if err := c.Trigger(desk.Notice{Event: "regional_advice.answered", Category: "decision", Priority: "normal", Title: "Your " + strings.ToLower(adviceKinds.Label(x.Kind)) + " was " + words, Body: strings.TrimSpace(x.Title + ". " + response), Kind: "regional_advice", ID: orgstructure.ShortID(c.Args[0]), Sender: c.Person.UserID}, x.Author); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Answer sent."}, c.Audit("regional_advice.answered", "RegionalAdvice", c.Args[0], map[string]any{"answer": answer, "response": cut(response, 200)})
}
