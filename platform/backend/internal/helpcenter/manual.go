package helpcenter

import (
	"bytes"
	"context"
	"html/template"
	"net/url"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

const (
	// CompleteManualPath is every published guide in one file.
	CompleteManualPath = "/help/export/complete"
	roleManualPath     = "/help/export/role/"
)

// ManualPath is where a role's own manual is downloaded.
func ManualPath(role string) string {
	return roleManualPath + strings.TrimPrefix(rules.Roles[role].Guide, "role-")
}

// Manual answers the manuals' addresses: a role's, for that role and for
// help managers, and the complete one for managers.
func (s *Service) Manual(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	target = strings.TrimSuffix(target, "/")
	slug, forRole := strings.CutPrefix(target, roleManualPath)
	if target != CompleteManualPath && (!forRole || !slugPart.MatchString(slug)) {
		return nil, false
	}
	return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
		if at := rules.Roles[p.ActiveRole]; !at.Page || !at.View {
			return "", nil, true, pagegate.ErrForbidden
		}
		r := &reader{s: s, ctx: ctx, p: p, role: p.ActiveRole}
		manager, err := r.manager()
		if err != nil {
			return "", nil, true, err
		}
		m := manual{Title: "Edify Authorised Manual", Readers: "Authorised administration", Made: s.now().In(zone).Format("2 Jan 2006")}
		file := "edify-authorised-manual.html"
		r.role = ""
		if forRole {
			role, known := rules.GuideRoles[slug]
			if !known {
				role, known = rules.GuideRoles[strings.ReplaceAll(slug, "-", "_")]
			}
			switch {
			case !known:
				return "", nil, true, pagegate.ErrNotAvailable
			case role != p.ActiveRole && !manager:
				return "", nil, true, workbook.Refusal("You can export only your own role manual.")
			}
			name := roleName(role)
			m.Title, m.Readers, r.role, file = name+" Manual", name, role, "edify-"+slug+"-manual.html"
		} else if !manager {
			return "", nil, true, pagegate.ErrForbidden
		}
		list, err := r.articles(r.visible(), "c.sort_order, "+byTitle)
		if err != nil {
			return "", nil, true, err
		}
		for _, a := range list {
			m.Articles = append(m.Articles, manualArticle{Title: a.title, Summary: a.summary, Area: a.categoryName, Version: a.version,
				Reviewed: day(a.lastReviewed), Sections: a.content})
		}
		var b bytes.Buffer
		if err := manualPage.Execute(&b, m); err != nil {
			return "", nil, true, err
		}
		return file, b.Bytes(), true, nil
	}, true
}

// offerManuals puts a reader's own manual on the home, and the manager on a
// help manager's.
func (r *reader) offerManuals(home *screensv1.GetPageResponse) error {
	own := opens("Download my role's manual", ManualPath(r.role), false)
	own.Download = true
	home.Header.Actions = append(home.Header.Actions, own)
	manager, err := r.manager()
	if manager {
		home.Header.Actions = append([]*screensv1.PageAction{opens("Manage the Knowledge Center", ManagePath, false)}, home.Header.Actions...)
	}
	return err
}

type manual struct {
	Title, Readers, Made string
	Articles             []manualArticle
}

type manualArticle struct {
	Title, Summary, Area, Reviewed string
	Version                        int
	Sections                       []Section
}

// manualPage is pages/help/manual_export.html, with its styles in the file:
// a manual is read away from Edify.
var manualPage = template.Must(template.New("manual").Funcs(template.FuncMap{"next": func(i int) int { return i + 1 }}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Title}} · Edify</title>
<style>
body{font:16px/1.55 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;color:#1c2430;background:#fff;max-width:46rem;margin:0 auto;padding:2rem 1.25rem}
h1{font-size:1.9rem;line-height:1.2;margin:.25rem 0 .75rem}h2{font-size:1.35rem;line-height:1.3;margin:0 0 .5rem}h3{font-size:1.05rem;margin:1.25rem 0 .25rem}
p{margin:.4rem 0}ul,ol{padding-left:1.4rem;margin:.4rem 0}li{margin:.2rem 0}a{color:#0b5c8a}
.eyebrow,footer{color:#5a6675;font-size:.875rem}article{border-top:1px solid #d6dce3;margin-top:2rem;padding-top:1.5rem}footer{margin-top:1rem}
@media print{body{max-width:none;padding:0;font-size:11pt}article{break-before:page;border:0;margin:0;padding:0}h2,h3{break-after:avoid}}
</style></head>
<body><p class="eyebrow">Edify Knowledge Center</p>
<h1>{{.Title}}</h1>
<p>Generated {{.Made}}. This manual holds the published Knowledge Center articles for {{.Readers}}.</p>
<h2>Contents</h2>
{{if .Articles}}<ol>{{range $i, $a := .Articles}}<li><a href="#a{{next $i}}">{{$a.Title}}</a>, version {{$a.Version}}</li>{{end}}</ol>{{else}}<p>No article is published for this manual yet.</p>{{end}}
{{range $i, $a := .Articles}}<article id="a{{next $i}}"><p class="eyebrow">{{$a.Area}}</p><h2>{{$a.Title}}</h2><p>{{$a.Summary}}</p>
{{range $a.Sections}}<section><h3>{{.Heading}}</h3>{{if .Body}}<p>{{.Body}}</p>{{end}}{{if .Items}}<ul>{{range .Items}}<li>{{.}}</li>{{end}}</ul>{{end}}</section>
{{end}}<footer>Article version {{$a.Version}}{{if $a.Reviewed}} · Reviewed {{$a.Reviewed}}{{end}}</footer></article>
{{end}}</body></html>
`))
