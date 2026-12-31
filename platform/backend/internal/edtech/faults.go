package edtech

import (
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A fault is reported by anyone who works with the school, followed with the
// vendor by the Project Coordinator, and closed by them once it works again.

type fault struct {
	ID, School, SchoolName, Country, Deployment, What, Photo, Status, Vendor, VendorName, Fix, Reporter, ReporterName string
	Units                                                                                                             int
	Reported                                                                                                          time.Time
	Sent                                                                                                              *time.Time
	Fixed                                                                                                             *time.Time
}

const faultSQL = `SELECT f.id::text, f.school_id, s.name, f.country_id::text, f.deployment_id, f.what, f.photo, f.status, COALESCE(f.vendor_id::text, ''), COALESCE(v.name, ''), f.fix_note, f.reported_by, COALESCE(u.name, ''), f.units, f.reported_at, f.sent_at, f.fixed_on
 FROM edtech.fault f JOIN school s ON s.id = f.school_id LEFT JOIN edtech.vendor v ON v.id = f.vendor_id LEFT JOIN "user" u ON u.id = f.reported_by WHERE `

var faultStates = map[string][2]string{"open": {"Reported", "danger"}, "vendor": {"With the vendor", "warning"}, "fixed": {"Fixed, to be confirmed", "info"}, "closed": {"Closed", "success"}}

func (v *view) faults(where string, args ...any) ([]fault, error) {
	rows, err := v.s.db.Query(v.ctx, faultSQL+where+` ORDER BY f.status = 'closed', f.reported_at DESC, f.id`, args...)
	if err != nil {
		return nil, fail("reading the faults", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[fault])
}

func (v *view) faultTable(title, none string, list []fault) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, f := range list {
		state := faultStates[f.Status]
		row := regional.RowOf(regional.Link(f.SchoolName, schoolPage(f.School)), regional.Cell(f.What), regional.Cell(regional.Count(f.Units)), regional.Badge(state[0], state[1]), regional.Cell(regional.OrNone(f.VendorName)), regional.Cell(regional.When(&f.Reported)+", "+f.ReporterName), regional.Cell(regional.OrNone(f.Fix)))
		if v.plans(f.Country) {
			at := Root + "/faults/" + f.ID
			switch f.Status {
			case "open":
				desk.Act(row, desk.Menu("Send to a vendor", at+"/vendor"), desk.Menu("Mark as fixed", at+"/fixed"))
			case "vendor":
				desk.Act(row, desk.Menu("Mark as fixed", at+"/fixed"))
			case "fixed":
				desk.Act(row, desk.Menu("Close", at+"/close"), desk.Menu("Reopen", at+"/reopen"))
			}
		}
		rows = append(rows, row)
	}
	return regional.Paged(title, none, cols("School", "Fault", "#Devices", "State", "Vendor", "Reported", "What was done"), rows, v.query, "faults_page")
}

func faultForm(c *call) (*sheet, error) {
	s, found, err := readSchool(c, c.Q, c.Args[0])
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, closed()
	}
	if !c.who.plans(s.Country) {
		in, err := c.who.visits(c, s, c.Now)
		if err != nil {
			return nil, err
		}
		if !in {
			return nil, closed()
		}
	}
	if s.Closed {
		return nil, desk.Refuse("%s is closed.", s.Name)
	}
	kit, err := c.Pairs(`SELECT id, `+countSQL("quantity", "asset_type")+` || ', delivered ' || to_char(deployed_on, 'DD Mon YYYY') FROM impact_edtech_deployment WHERE school_id = $1 AND deleted_at IS NULL AND verification_status = 'confirmed' ORDER BY deployed_on DESC, id`, s.ID)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Report a fault", sub: s.Name, submit: "Report", about: s, above: []*desk.Item{desk.Line("The Project Coordinator follows it up.")}, in: []in{
		{name: "equipment", label: "Equipment", kind: "select", pick: kit, blank: "Not in the list"},
		{name: "what", label: "What is wrong", kind: "textarea", must: true, long: 2000},
		{name: "units", label: "How many devices", kind: "number", value: "1", must: true, least: 1, most: 10000},
		{name: "photo", label: "Photo", kind: "file", help: "Optional. Do not show children."}}}, nil
}

func saveFault(c *call, f *sheet) (desk.Answer, error) {
	s := f.about.(school)
	photo, _, err := c.keep("photo")
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.fault (school_id, country_id, deployment_id, what, units, photo, reported_by, reported_at) VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8) RETURNING id::text`,
		[]any{s.ID, s.Country, c.text("equipment"), c.text("what"), c.whole("units"), photo, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	at, _ := c.who.placeOf(s.Country)
	if err := c.tell(office{officeCoordinator, s.Country}, at.Region.ID, "schools", s.ID, "Equipment fault", s.Name+": "+c.text("what"), "high"); err != nil {
		return desk.Answer{}, err
	}
	return done("Reported. The Project Coordinator has been told."), c.Audit("edtech.fault_reported", "EdTechFault", id, map[string]any{"school": s.ID, "units": c.whole("units")})
}

func (c *call) theFault(states ...string) (fault, error) {
	list, err := desk.Rows[fault](c.Call, faultSQL+`f.id::text = $1`+c.lock("f"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return fault{}, err
	}
	if len(list) == 0 || !c.who.plans(list[0].Country) {
		return fault{}, closed()
	}
	if !strings.Contains(strings.Join(states, " "), list[0].Status) {
		return fault{}, desk.Refuse("This fault is already %s.", lower1(faultStates[list[0].Status][0]))
	}
	return list[0], nil
}

func faultVendor(c *call) (*sheet, error) {
	f, err := c.theFault("open")
	if err != nil {
		return nil, err
	}
	vendors, err := c.Pairs(`SELECT id::text, concat_ws(', ', name, NULLIF(contact, ''), NULLIF(phone, '')) FROM edtech.vendor WHERE active AND $1::uuid = ANY(countries) ORDER BY name`, f.Country)
	if err != nil {
		return nil, err
	}
	// One message to a vendor names every fault it has to fix.
	others, err := c.Pairs(`SELECT f.id::text, s.name || ': ' || left(f.what, 120) FROM edtech.fault f JOIN school s ON s.id = f.school_id WHERE f.country_id = $1::uuid AND f.status = 'open' AND f.id <> $2::uuid ORDER BY s.name, f.reported_at, f.id LIMIT 50`, f.Country, f.ID)
	if err != nil {
		return nil, err
	}
	x := &sheet{title: "Send to a vendor", sub: f.SchoolName, submit: "Save", about: f, above: []*desk.Item{desk.Line(f.What), desk.Line("Call or write to the vendor yourself, once for all its faults. This keeps the day you did.")}, in: []in{
		{name: "vendor", label: "Vendor", kind: "select", must: true, pick: vendors, blank: "Choose a vendor"}}}
	if len(others) > 0 {
		x.in = append(x.in, in{name: "with", label: "Other faults in the same message", kind: "checklist", pick: others})
	}
	x.in = append(x.in, in{name: "note", label: "What was agreed", kind: "textarea", must: true, long: 2000})
	return x, nil
}

func saveFaultVendor(c *call, s *sheet) (desk.Answer, error) {
	f := s.about.(fault)
	ids := append([]string{f.ID}, c.Values.List("with")...)
	n, err := c.Exec(`UPDATE edtech.fault SET status = 'vendor', vendor_id = $2::uuid, sent_at = $3, fix_note = $4 WHERE id::text = ANY($1) AND country_id = $5::uuid AND status = 'open'`, ids, c.text("vendor"), c.Now, c.text("note"), f.Country)
	if err != nil {
		return desk.Answer{}, err
	}
	for _, id := range ids {
		if err := c.Audit("edtech.fault_sent", "EdTechFault", id, map[string]any{"vendor": c.text("vendor"), "note": c.text("note"), "together": len(ids)}); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Saved for " + regional.Plural(int(n), "fault", "faults") + "."), nil
}

func faultFixed(c *call) (*sheet, error) {
	f, err := c.theFault("open", "vendor")
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Mark as fixed", sub: f.SchoolName, submit: "Save", about: f, above: []*desk.Item{desk.Line(f.What)}, in: []in{
		{name: "on", label: "Fixed on", kind: "date", value: c.Today().Format(time.DateOnly), must: true, past: true}, {name: "note", label: "What was done", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveFaultFixed(c *call, s *sheet) (desk.Answer, error) {
	f := s.about.(fault)
	if c.day("on").Before(f.Reported.UTC().Truncate(24 * time.Hour)) {
		return desk.Answer{}, desk.Refuse("It was reported on %s. It cannot be fixed before that.", regional.When(&f.Reported))
	}
	if _, err := c.Exec(`UPDATE edtech.fault SET status = 'fixed', fixed_on = $2, fix_note = $3 WHERE id = $1::uuid`, f.ID, c.day("on"), c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	c.says("schools", f.School, "Fault fixed", f.SchoolName+": "+f.What, "normal", f.Reporter)
	return done("Saved. Close it once the school says it works."), c.Audit("edtech.fault_fixed", "EdTechFault", f.ID, map[string]any{"on": iso(c.day("on")), "note": c.text("note")})
}

func faultClose(c *call) (*sheet, error) {
	f, err := c.theFault("fixed")
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Close the fault", sub: f.SchoolName, submit: "Close", about: f, above: []*desk.Item{desk.Line(f.What), desk.Line(f.Fix)}, in: []in{{name: "works", label: "The school confirmed it works", kind: "checkbox", must: true}}}, nil
}

func faultReopen(c *call) (*sheet, error) {
	f, err := c.theFault("fixed")
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Reopen the fault", sub: f.SchoolName, submit: "Reopen", about: f, in: []in{{name: "note", label: "What is still wrong", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveFaultClose(works bool) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, s *sheet) (desk.Answer, error) {
		f := s.about.(fault)
		if works {
			if _, err := c.Exec(`UPDATE edtech.fault SET status = 'closed', closed_by = $2, closed_at = $3 WHERE id = $1::uuid`, f.ID, c.Person.UserID, c.Now); err != nil {
				return desk.Answer{}, err
			}
			return done("Closed."), c.Audit("edtech.fault_closed", "EdTechFault", f.ID, nil)
		}
		to := "open"
		if f.Vendor != "" {
			to = "vendor"
		}
		if _, err := c.Exec(`UPDATE edtech.fault SET status = $2, fixed_on = NULL, fix_note = $3 WHERE id = $1::uuid`, f.ID, to, c.text("note")); err != nil {
			return desk.Answer{}, err
		}
		return done("Reopened."), c.Audit("edtech.fault_reopened", "EdTechFault", f.ID, map[string]any{"note": c.text("note")})
	}
}
