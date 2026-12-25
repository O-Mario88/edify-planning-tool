package edtech

import (
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// What an administrator sets: which projects are EdTech ones, who approves
// for the organization, and what the platform suggests.

func settingForms() []act {
	return []act{
		{"/settings/projects/" + key, projectForm, saveProject},
		{"/settings/approvers/new", approverForm, saveApprover},
		{"/settings/approvers/" + ref + "/end", approverEnd, saveApproverEnd},
		{"/settings/rules/([a-z]+)", ruleForm, saveRule},
	}
}

var approverKinds = desk.Choices{{approvesStrategy, "Chief Operating Officer: approves the EdTech strategy"}, {approvesStories, "Development team: approves stories"}}

type projectSetting struct {
	ID, Code, Name, Manager string
	On                      bool
}

const settingSQL = `SELECT j.id, COALESCE(j.code, ''), j.name, COALESCE(u.name, ''), ` + regional.EdTechProject + ` FROM project j LEFT JOIN staff_profile m ON m.id = j.manager_staff_id LEFT JOIN "user" u ON u.id = m.user_id WHERE j.deleted_at IS NULL AND `

func projectForm(c *call) (*sheet, error) {
	if err := c.administers(); err != nil {
		return nil, err
	}
	list, err := desk.Rows[projectSetting](c.Call, settingSQL+`j.id = $1`, c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, closed()
	}
	on := "no"
	if list[0].On {
		on = "yes"
	}
	return &sheet{title: "Is this an EdTech project?", sub: list[0].Name, submit: "Save", about: list[0], above: []*desk.Item{desk.Line("Its Project Coordinator then plans and records EdTech in their country.")}, in: []in{{name: "on", label: "EdTech project", kind: "select", value: on, must: true, pick: desk.Choices{{"yes", "Yes"}, {"no", "No"}}}}}, nil
}

func saveProject(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(projectSetting)
	if _, err := c.Exec(`INSERT INTO edtech.project (project_id, is_edtech, set_by, set_at) VALUES ($1, $2, $3, $4) ON CONFLICT (project_id) DO UPDATE SET is_edtech = excluded.is_edtech, set_by = excluded.set_by, set_at = excluded.set_at`, p.ID, c.text("on") == "yes", c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", Root+"/settings"), c.Audit("edtech.project_set", "Project", p.ID, map[string]any{"edtech": c.text("on")})
}

func approverForm(c *call) (*sheet, error) {
	if err := c.administers(); err != nil {
		return nil, err
	}
	people, err := c.Pairs(`SELECT id, name || ' (' || email || ')' FROM "user" WHERE is_active AND deleted_at IS NULL ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Appoint an approver", submit: "Appoint", about: people, above: []*desk.Item{desk.Line("They read only what is put to them. Their account and role stay as they are.")}, in: []in{
		{name: "kind", label: "Office", kind: "select", must: true, pick: approverKinds, blank: "Choose"}, {name: "person", label: "Person", kind: "select", must: true, pick: people, blank: "Choose"},
		{name: "from", label: "From", kind: "date", value: c.Today().Format(time.DateOnly), must: true}, {name: "to", label: "Until", kind: "date", ahead: true, help: "Leave empty when it has no end."}}}, nil
}

func saveApprover(c *call, f *sheet) (desk.Answer, error) {
	from, to := c.day("from"), c.day("to")
	if to != nil && to.Before(*from) {
		return desk.Answer{}, desk.Refuse("It ends before it starts. Check the two days.")
	}
	var twin bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM edtech.approver WHERE kind = $1 AND user_id = $2 AND ended_at IS NULL AND (ends_on IS NULL OR ends_on >= $3::date))`, []any{c.text("kind"), c.text("person"), c.Today()}, &twin); err != nil {
		return desk.Answer{}, err
	}
	if twin {
		return desk.Answer{}, desk.Refuse("They hold this office already.")
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.approver (kind, user_id, starts_on, ends_on, created_by, created_at) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`, []any{c.text("kind"), c.text("person"), from, to, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	c.says("workspace", "", "You approve for EdTech", approverKinds.Label(c.text("kind"))+".", "normal", c.text("person"))
	return done("Appointed.", Root+"/settings"), c.Audit("edtech.approver_appointed", "EdTechApprover", id, map[string]any{"kind": c.text("kind"), "user": c.text("person"), "from": iso(from), "to": iso(to)})
}

func approverEnd(c *call) (*sheet, error) {
	if err := c.administers(); err != nil {
		return nil, err
	}
	var id, name string
	found, err := c.One(`SELECT a.id::text, COALESCE(u.name, '') FROM edtech.approver a LEFT JOIN "user" u ON u.id = a.user_id WHERE a.id::text = $1 AND a.ended_at IS NULL`+c.lock("a"), []any{orgstructure.LongID(c.Args[0])}, &id, &name)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, closed()
	}
	return &sheet{title: "End the appointment", sub: name, submit: "End it", about: id, above: []*desk.Item{desk.Line("What waits for them stays waiting for whoever holds the office next.")}}, nil
}

func saveApproverEnd(c *call, f *sheet) (desk.Answer, error) {
	id := f.about.(string)
	if _, err := c.Exec(`UPDATE edtech.approver SET ended_at = $2 WHERE id = $1::uuid`, id, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Ended.", Root+"/settings"), c.Audit("edtech.approver_ended", "EdTechApprover", id, nil)
}

func (v *view) settings([]string) (*screensv1.GetPageResponse, error) {
	h := &screensv1.PageHeader{Title: "EdTech Settings", Description: "Which projects are EdTech ones, who approves for the organization, what the platform suggests and the categories of student projects.", Actions: []*screensv1.PageAction{desk.Button("Appoint an approver", Root+"/settings/approvers/new", true)}}
	rows, err := v.s.db.Query(v.ctx, settingSQL+`j.status NOT IN ('closed', 'cancelled', 'archived') ORDER BY 5 DESC, j.name, j.id`)
	if err != nil {
		return nil, fail("reading the projects", err)
	}
	projects := []*screensv1.PageRow{}
	for rows.Next() {
		var p projectSetting
		if err := rows.Scan(&p.ID, &p.Code, &p.Name, &p.Manager, &p.On); err != nil {
			rows.Close()
			return nil, err
		}
		said, tone := "No", "neutral"
		if p.On {
			said, tone = "Yes", "success"
		}
		row := regional.RowOf(&screensv1.PageCell{Text: p.Name, Strong: true}, regional.Cell(regional.OrNone(p.Code)), regional.Cell(regional.OrNone(p.Manager)), regional.Badge(said, tone))
		desk.Act(row, desk.Menu("Change", Root+"/settings/projects/"+p.ID))
		projects = append(projects, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fail("reading the projects", err)
	}
	rows, err = v.s.db.Query(v.ctx, `SELECT a.id::text, a.kind, COALESCE(u.name, ''), a.starts_on, a.ends_on FROM edtech.approver a LEFT JOIN "user" u ON u.id = a.user_id WHERE a.ended_at IS NULL ORDER BY a.kind, a.starts_on, a.id`)
	if err != nil {
		return nil, fail("reading the approvers", err)
	}
	approvers := []*screensv1.PageRow{}
	for rows.Next() {
		var id, kind, name string
		var from time.Time
		var to *time.Time
		if err := rows.Scan(&id, &kind, &name, &from, &to); err != nil {
			rows.Close()
			return nil, err
		}
		row := regional.RowOf(&screensv1.PageCell{Text: name, Strong: true}, regional.Cell(approverKinds.Label(kind)), regional.Cell(dayWords(from)), regional.Cell(regional.When(to)))
		desk.Act(row, desk.Menu("End", Root+"/settings/approvers/"+id+"/end"))
		approvers = append(approvers, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fail("reading the approvers", err)
	}
	all, err := readRules(v.ctx, v.s.db)
	if err != nil {
		return nil, err
	}
	suggested := []*screensv1.PageRow{}
	for _, r := range rules {
		r = all[r.Code]
		said, tone := "On", "success"
		if !r.On {
			said, tone = "Off", "neutral"
		}
		row := regional.RowOf(&screensv1.PageCell{Text: r.Name, Strong: true}, regional.Cell(regional.Count(r.Amount)), regional.Cell(r.Unit), regional.Cell(officeName(r.To)), regional.Badge(said, tone))
		desk.Act(row, desk.Menu("Change", Root+"/settings/rules/"+r.Code))
		suggested = append(suggested, row)
	}
	categories, err := v.categoriesTable()
	if err != nil {
		return nil, err
	}
	h.Actions = append(h.Actions, desk.Button("Add a project category", Root+"/settings/categories/new", false))
	return answer(h, regional.Table("Approvers", "Nobody is appointed yet. A strategy waits after the Regional Vice President until a Chief Operating Officer is.", cols("Person", "Office", "From", "Until"), approvers),
		regional.Table("Projects", "No open project.", cols("Project", "Code", "Project Coordinator", "EdTech project"), projects), regional.Table("Suggestions", "", cols("What is noticed", "#Amount", "Counted in", "For", "State"), suggested), categories), nil
}
