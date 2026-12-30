// Package regionaldesk makes the region's saves: the organization's
// structure, the Regional Vice President's tasks and priorities, what direct
// reports put to them, and the online training sessions
// (docs/migration/192-rvp-direct-reports.md).
//
// The existing application has none of these paths, so each route decides who
// may use it from orgstructure, the same way the pages do.
package regionaldesk

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/extrawork"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const root = regional.Root

const id = `([0-9a-zA-Z_-]{1,64})`

// Service holds what the saves need beyond the desk.
type Service struct {
	Files desk.Files
	// Work is the existing assignment engine: a regional task is one of its
	// assignments and moves through its states.
	Work *extrawork.Service
	// Region reads the figures a follow-up starts from.
	Region *regional.Service
}

// Routes are the region's saves.
func (s *Service) Routes() []desk.Route {
	list := slices.Concat(structureRoutes(), s.taskRoutes(), goalRoutes(), onlineRoutes(), adviceRoutes(), s.briefingRoutes())
	for i := range list {
		list[i].Open = true
	}
	return list
}

func access(c *desk.Call) (*orgstructure.Access, error) {
	return orgstructure.Resolve(c, c.Q, c.Person, c.Today())
}

// region is the region a form is about: the one its address names, or the
// only one where the person holds the permission.
func region(c *desk.Call, permission string) (*orgstructure.Access, orgstructure.Region, error) {
	a, err := access(c)
	if err != nil {
		return nil, orgstructure.Region{}, err
	}
	list := a.Regions(permission)
	want := c.Query.Get("region")
	if want == "" {
		want = c.Values.Text("region_id")
	}
	for _, r := range list {
		if want == "" || r.ID == want {
			return a, r, nil
		}
	}
	return a, orgstructure.Region{}, desk.Refuse(desk.NoPage)
}

func fy(c *desk.Call) string { return schooldirectory.OperationalFY(c.Now) }

// year is the fiscal year a form is for: the one asked for when the pages
// offer it, else today's.
func year(c *desk.Call) string {
	for _, v := range []string{c.Values.Text("fy"), c.Query.Get("fy")} {
		if slices.Contains(schooldirectory.FYOptions(c.Now), v) {
			return v
		}
	}
	return fy(c)
}

func countryChoices(list []orgstructure.Country) desk.Choices {
	out := desk.Choices{}
	for _, c := range list {
		out = append(out, [2]string{c.ID, c.Name})
	}
	return out
}

// chosen are the countries ticked, or a refusal when one is not offered.
func chosen(c *desk.Call, name string, offered []orgstructure.Country) ([]orgstructure.Country, error) {
	out := []orgstructure.Country{}
	for _, x := range c.Values.List(name) {
		i := slices.IndexFunc(offered, func(o orgstructure.Country) bool { return o.ID == x })
		if i < 0 {
			return nil, desk.Refuse("Choose countries from the list.")
		}
		out = append(out, offered[i])
	}
	return out, nil
}

func names(list []orgstructure.Country, whole string) string {
	if len(list) == 0 {
		return whole
	}
	out := []string{}
	for _, c := range list {
		out = append(out, c.Name)
	}
	return strings.Join(out, ", ")
}

// day reads a date field.
func day(c *desk.Call, name, missing string) (time.Time, error) {
	d, ok := desk.ISODay(c.Values.Text(name))
	if !ok {
		return d, desk.Refuse("%s", missing)
	}
	return d, nil
}

// must reads a text field that has to be filled and fit.
func must(c *desk.Call, name, missing string, most int) (string, error) {
	v := c.Values.Text(name)
	if v == "" {
		return "", desk.Refuse("%s", missing)
	}
	if len([]rune(v)) > most {
		return "", desk.Refuse("This is too long to save. Keep it under %d characters.", most)
	}
	return v, nil
}

func pickFile(name, label, help string) *desk.Item {
	return desk.Field(&desk.F{Kind: "file", Name: name, Label: label, Help: help, FilePurpose: "document"})
}

// takeFile keeps a sent file in the region's namespace; "" when none was.
func (s *Service) takeFile(c *desk.Call, name string) (evidence.Taken, error) {
	sent := c.Values.Text(name)
	if sent == "" {
		return evidence.Taken{}, nil
	}
	if s.Files == nil {
		return evidence.Taken{}, desk.Refuse("Files cannot be kept here yet. Save without one.")
	}
	file, err := evidence.Take(c, c.Tx(), sent, c.Person.UserID, c.Now)
	var gone *evidence.Refusal
	if errors.As(err, &gone) {
		return file, desk.Refuse("%s", gone.Message)
	}
	if err != nil {
		return file, err
	}
	return file, desk.KeepFile(c, s.Files, evidence.Namespace, regional.FileNamespace, file.Stored, file.MIME)
}

func dayWords(t time.Time) string { return t.Format("2 Jan 2006") }

func isoText(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}
