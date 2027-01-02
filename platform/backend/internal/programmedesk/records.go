package programmedesk

import (
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
)

var complianceStatuses = desk.Choices{{"Compliant", "Compliant"}, {"Due Soon", "Due soon"}, {"Expired", "Expired"}, {"Missing", "Missing"}}

func field(kind, name, label, value string, most int32, placeholder string) *desk.Item {
	f := &desk.F{Name: name, Label: label, Kind: kind, Value: value, Placeholder: placeholder}
	if most > 0 {
		f.MaxLength = &most
	}
	return desk.Field(f)
}

func whole(name, label, value string) *desk.Item {
	return desk.Field(&desk.F{Name: name, Label: label, Kind: "number", Value: value, Min: proto.Float64(0), Step: proto.Float64(1)})
}

// amount is a stored amount as the form shows it: none for zero, and no
// decimals where it has none.
func amount(raw string) string {
	raw = strings.TrimSuffix(raw, ".00")
	if raw == "0" {
		return ""
	}
	return raw
}

// payDrawer is compensation_drawer: one employee's pay record, or its first.
func (s *Service) payDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	where, args, err := ofPerson(c)
	if err != nil {
		return nil, err
	}
	rows, err := desk.Rows[struct {
		Name, Country, Title, Band, Currency, Base, Allowances, Medical, Pension, Other string
		Effective, Review                                                               *time.Time
		Status                                                                          string
	}](c, `SELECT u.name, COALESCE(sp.country, ''), COALESCE(NULLIF(sp.title, ''), u.active_role, ''), COALESCE(r.salary_band, ''), COALESCE(r.currency, '`+homecountry.Currency+`'), COALESCE(r.base_salary, 0)::text,
  COALESCE(r.allowances, 0)::text, COALESCE(r.medical_cover, 'none'), COALESCE(r.pension_scheme, ''), COALESCE(r.other_benefits, ''), r.effective_date, r.next_review_date, COALESCE(r.status, 'HR Review')
FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id LEFT JOIN hr_compensation r ON r.staff_id = sp.id WHERE sp.id = $1 AND `+where, args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Employee not found.")
	}
	r := rows[0]
	return desk.Form("Compensation · "+r.Name, r.Country+" · "+r.Title, "Save record",
		field("text", "salary_band", "Salary band", r.Band, 64, ""),
		desk.Select("currency", "Currency", r.Currency, false, choices(hrforms.Currencies).Options("")),
		whole("base_salary", "Base salary (monthly)", amount(r.Base)),
		whole("allowances", "Allowances (monthly)", amount(r.Allowances)),
		desk.Select("medical_cover", "Medical cover", r.Medical, false, choices(hrforms.MedicalCovers).Options("")),
		field("text", "pension_scheme", "Pension or social security scheme", r.Pension, 128, homecountry.Example("e.g. NSSF", "e.g. the national fund")),
		desk.Area("other_benefits", "Other benefits", r.Other, false, 0, ""),
		desk.Day("effective_date", "Effective from", iso(r.Effective), false, ""),
		desk.Day("next_review_date", "Next pay review", iso(r.Review), false, ""),
		desk.Select("status", "Status", r.Status, false, choices(hrforms.CompensationStatuses).Options(""))), nil
}

// savePay is compensation_save for the employee the address names.
func (s *Service) savePay(c *desk.Call) (desk.Answer, error) {
	c.Values["staff_id"] = c.Args[0]
	words, err := s.Forms.SaveCompensation(c, c.Person, c.Values, c.Origin)
	return desk.Answer{Message: words, Redirect: hrforms.CompensationPath}, said(err)
}

type evidence struct {
	Staff, Requirement, Name, About, Person, Status, Link string
	Expiry                                                *time.Time
	By                                                    *string
}

func evidenceOf(c *desk.Call) (*evidence, error) {
	where, args, err := ofPerson(c)
	if err != nil {
		return nil, err
	}
	rows, err := desk.Rows[evidence](c, `SELECT r.staff_id, q.id, q.name, COALESCE(q.description, ''), u.name, r.status, COALESCE(r.document_url, ''), r.expiry_date, (SELECT v.name FROM "user" v WHERE v.id = r.verified_by_id)
FROM hr_employee_compliance_record r JOIN hr_compliance_requirement q ON q.id = r.requirement_id JOIN staff_profile sp ON sp.id = r.staff_id JOIN "user" u ON u.id = sp.user_id WHERE r.id = $1 AND `+where, args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Compliance record not found.")
	}
	return &rows[0], nil
}

// evidenceDrawer is compliance_record_drawer.
func (s *Service) evidenceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, err := evidenceOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form(r.Name, r.Person+" · "+complianceStatuses.Label(r.Status), "Save", desk.Facts("Requirement", r.About, "Verified by", text(r.By)),
		field("text", "document_url", "Link to the evidence", r.Link, 512, "Where the signed document is filed"),
		desk.Day("expiry_date", "Expires on", iso(r.Expiry), false, "Leave blank if it does not expire."),
		desk.Tick("verified", "I have checked the evidence", false, "")), nil
}

// saveEvidence is compliance_evidence_save for the record the address names.
func (s *Service) saveEvidence(c *desk.Call) (desk.Answer, error) {
	r, err := evidenceOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	c.Values["staff_id"], c.Values["requirement_id"] = r.Staff, r.Requirement
	words, err := s.Forms.RecordEvidence(c, c.Person, c.Values, c.Origin)
	return desk.Answer{Message: words, Redirect: hrforms.CompliancePath}, said(err)
}
