package teacherlearning

import (
	"context"
	"errors"
	"net/url"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/detailpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

var resourceKinds = desk.Choices{{"digital", "Digital resource"}, {"material", "Training material"}}

func (v *view) resourcesPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) > 0 {
		return nil, gone()
	}
	courses, err := pairsOf(v.ctx, v.s.DB, "reading the courses", `SELECT ARRAY[id::text, name]::text[] FROM teacher_learning.course ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	course := v.filter("course", "Course", "Every course", courses)
	w := where{}
	w.and("r.active")
	w.and("r.kind = %s", v.tab)
	if course.Value != "" {
		w.and("r.course_id::text = %s", course.Value)
	}
	type item struct{ ID, Title, Course, About, Language, Link, File, By string }
	list, pager, total, err := window[item](v, "reading the resources", "resources_page", `r.id::text, r.title, COALESCE(k.name, ''), r.about, r.language, r.link, r.file_name, COALESCE((SELECT u.name FROM "user" u WHERE u.id = r.created_by), '')`, `teacher_learning.resource r LEFT JOIN teacher_learning.course k ON k.id = r.course_id`, w, "lower(r.title), r.id")
	if err != nil {
		return nil, err
	}
	rows, runs := []*screensv1.PageRow{}, len(v.managed()) > 0
	for _, x := range list {
		where, words := x.Link, "Open"
		if x.File != "" {
			where, words = Root+"/resources/file/"+x.ID, "Download "+x.File
		}
		r := regional.RowOf(regional.Cell(x.Title), regional.Cell(regional.OrNone(x.Course)), regional.Cell(regional.OrNone(x.Language)), regional.Cell(regional.OrNone(x.About)), regional.Cell(x.By), regional.Link(words, where))
		if runs {
			desk.Act(r, desk.Menu("Edit", Root+"/resources/"+x.ID+"/edit"), desk.Menu("Take away", Root+"/resources/"+x.ID+"/remove"))
		}
		rows = append(rows, r)
	}
	h := v.header("Learning Resources", "What helps teachers learn online, and what helps staff support them.")
	if runs {
		h.Actions = []*screensv1.PageAction{desk.Button("Add a resource", Root+"/resources/new?kind="+v.tab, true)}
	}
	f := v.filters(course)
	return answer(h, f, tableOf("Resources", "Nothing here yet.", pager, total, cols("Title", "Course", "Language", "What it is for", "Added by", "Resource"), rows)), nil
}

func (s *Service) resourceRoutes() []desk.Route {
	r := Root + "/resources/" + uuidPart
	return []desk.Route{
		{Path: Root + "/resources/new", Drawer: s.resourceForm, Save: s.saveResource},
		{Path: r + "/edit", Drawer: s.resourceForm, Save: s.saveResource},
		{Path: r + "/remove", Drawer: desk.Confirm("Take this resource away", "", "Nobody sees it in the list any more. Its file is kept.", "Take away"), Save: s.removeResource},
	}
}

func (s *Service) resourceForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	if _, _, err := s.runner(c); err != nil {
		return nil, err
	}
	var title, course, about, language, link string
	kind, name := c.Query.Get("kind"), "Add a resource"
	if len(c.Args) > 0 {
		name = "Edit the resource"
		if found, err := c.One(`SELECT title, kind, COALESCE(course_id::text, ''), about, language, link FROM teacher_learning.resource WHERE id = $1::uuid AND active`, []any{c.Args[0]}, &title, &kind, &course, &about, &language, &link); err != nil {
			return nil, err
		} else if !found {
			return nil, desk.Refuse("This resource is not here any more.")
		}
	}
	courses, err := c.Pairs(`SELECT id::text, name FROM teacher_learning.course WHERE active ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	out := []*desk.Item{desk.Input("text", "title", "Title", title, true), desk.Select("kind", "Kind", kind, true, resourceKinds.Options("Choose")), desk.Select("course", "Course", course, false, courses.Options("No course")), desk.Input("text", "language", "Language", language, false), desk.Area("about", "What it is for", about, false, 1000, ""), desk.Field(&desk.F{Kind: "text", Name: "link", Label: "Web address", Value: link, Placeholder: "https://"})}
	if s.Files != nil {
		out = append(out, desk.Field(&desk.F{Kind: "file", Name: "file", Label: "Or a file", FilePurpose: "document"}))
	}
	return desk.Form(name, "", "Save", out...), nil
}

func (s *Service) saveResource(c *desk.Call) (desk.Answer, error) {
	if _, _, err := s.runner(c); err != nil {
		return desk.Answer{}, err
	}
	v := c.Values
	title, kind, link := cut(v.Text("title"), 200), v.Text("kind"), v.Text("link")
	if title == "" || !resourceKinds.Has(kind) {
		return desk.Answer{}, desk.Refuse("Give a title and choose the kind.")
	}
	if link != "" {
		if u, err := url.Parse(link); err != nil || u.Scheme != "https" || u.Host == "" || len(link) > 500 {
			return desk.Answer{}, desk.Refuse("The web address must begin with https://.")
		}
	}
	var course *string
	if id := v.Text("course"); id != "" {
		if found, err := c.One(`SELECT true FROM teacher_learning.course WHERE id::text = $1`, []any{id}, new(bool)); err != nil {
			return desk.Answer{}, err
		} else if !found {
			return desk.Answer{}, desk.Refuse("Choose the course from the list.")
		}
		course = &id
	}
	var name, stored, mime string
	if sent := v.Text("file"); sent != "" {
		if s.Files == nil {
			return desk.Answer{}, desk.Refuse("Files cannot be kept here yet. Give a web address.")
		}
		file, err := evidence.Take(c, c.Tx(), sent, c.Person.UserID, c.Now)
		var wrong *evidence.Refusal
		if errors.As(err, &wrong) {
			return desk.Answer{}, desk.Refuse("%s", wrong.Message)
		}
		if err != nil {
			return desk.Answer{}, err
		}
		if err := desk.KeepFile(c, s.Files, evidence.Namespace, FileNamespace, file.Stored, file.MIME); err != nil {
			return desk.Answer{}, err
		}
		name, stored, mime = cut(file.Name, 255), file.Stored, file.MIME
	}
	about, language := cut(v.Text("about"), 1000), cut(v.Text("language"), 40)
	var id string
	if len(c.Args) > 0 {
		id = c.Args[0]
		n, err := c.Exec(`UPDATE teacher_learning.resource SET title = $2, kind = $3, course_id = $4::uuid, about = $5, language = $6, link = $7, file_name = CASE WHEN $9::text <> '' THEN $8 ELSE file_name END, content_type = CASE WHEN $9::text <> '' THEN $10 ELSE content_type END, stored_name = CASE WHEN $9::text <> '' THEN $9::text ELSE stored_name END, updated_at = $11 WHERE id = $1::uuid AND active AND ($7 <> '' OR $9::text <> '' OR stored_name <> '')`,
			id, title, kind, course, about, language, link, name, stored, mime, c.Now)
		if err != nil {
			return desk.Answer{}, err
		}
		if n == 0 {
			return desk.Answer{}, desk.Refuse("Give a web address or a file.")
		}
	} else {
		if link == "" && stored == "" {
			return desk.Answer{}, desk.Refuse("Give a web address or a file.")
		}
		if _, err := c.One(`INSERT INTO teacher_learning.resource (title, kind, course_id, about, language, link, file_name, stored_name, content_type, created_by, created_at, updated_at) VALUES ($1, $2, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $11) RETURNING id::text`, []any{title, kind, course, about, language, link, name, stored, mime, c.Person.UserID, c.Now}, &id); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "Saved."}, c.Audit("teacher_learning.resource_saved", "LearningResource", id, map[string]any{"title": title, "kind": kind})
}

func (s *Service) removeResource(c *desk.Call) (desk.Answer, error) {
	if _, _, err := s.runner(c); err != nil {
		return desk.Answer{}, err
	}
	if n, err := c.Exec(`UPDATE teacher_learning.resource SET active = false, updated_at = $2 WHERE id = $1::uuid AND active`, c.Args[0], c.Now); err != nil {
		return desk.Answer{}, err
	} else if n == 0 {
		return desk.Answer{}, desk.Refuse("This resource is not here any more.")
	}
	return desk.Answer{Message: "Taken away."}, c.Audit("teacher_learning.resource_removed", "LearningResource", c.Args[0], nil)
}

func (s *Service) resourceFile(id string) detailpages.FileExport {
	return func(ctx context.Context, p auth.Principal, q url.Values) (string, []byte, bool, error) {
		if _, err := s.view(ctx, p, pages["resources"], Root+"/resources", url.Values{}); err != nil {
			return "", nil, true, err
		}
		var name, stored string
		err := s.DB.QueryRow(ctx, `SELECT file_name, stored_name FROM teacher_learning.resource WHERE id::text = $1 AND active AND stored_name <> ''`, strings.TrimSpace(id)).Scan(&name, &stored)
		if none(err) || err == nil && s.Files == nil {
			return "", nil, true, gone()
		}
		if err != nil {
			return "", nil, true, fail("reading a resource", err)
		}
		body, err := s.Files.Get(ctx, FileNamespace, stored)
		return name, body, true, err
	}
}
