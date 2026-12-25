package desk

import (
	"context"
	"net/url"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// dressing adds the controls a page's own builder leaves out.
type dressing struct {
	match *regexp.Regexp
	draw  func(c *Call, page *screensv1.GetPageResponse) error
}

// Draw adds a page's controls that only a desk can save. The page's builder
// draws it as the existing application's feed does, which leaves out the
// buttons a phone could not press.
func (d *Desk) Draw(path string, draw func(c *Call, page *screensv1.GetPageResponse) error) {
	d.dressings = append(d.dressings, dressing{match: regexp.MustCompile(`^` + path + `/?$`), draw: draw})
}

// Dress draws them on a page, and opens the forms a desk saves.
func (d *Desk) Dress(ctx context.Context, p auth.Principal, path string, query url.Values, page *screensv1.GetPageResponse) error {
	if page.GetError() != "" {
		return nil
	}
	for _, x := range d.dressings {
		m := x.match.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		if err := x.draw(d.call(ctx, p, path, m[1:], query), page); err != nil {
			return err
		}
	}
	Forms(page, func(f *screensv1.PageForm) {
		if r, _ := d.find(path, f.GetKey(), true); f.GetKey() != "" && r != nil {
			f.CanSave = true
		}
	})
	return nil
}

// Blocks visits every block of a page, those inside others too.
func Blocks(page *screensv1.GetPageResponse, visit func(*screensv1.PageBlock)) {
	var walk func([]*screensv1.PageBlock)
	walk = func(list []*screensv1.PageBlock) {
		for _, b := range list {
			visit(b)
			walk(b.GetRecord().GetDetails())
			for _, r := range b.GetTable().GetRows() {
				walk(r.GetDetailBlocks())
			}
		}
	}
	walk(page.GetBlocks())
	for _, d := range page.GetDialogs() {
		walk(d.GetBlocks())
	}
}

// Forms visits every form of a page.
func Forms(page *screensv1.GetPageResponse, visit func(*screensv1.PageForm)) {
	Blocks(page, func(b *screensv1.PageBlock) {
		if f := b.GetForm(); f != nil {
			visit(f)
		}
	})
}

// Tables visits every table of a page.
func Tables(page *screensv1.GetPageResponse, visit func(*screensv1.PageTable)) {
	Blocks(page, func(b *screensv1.PageBlock) {
		if t := b.GetTable(); t != nil {
			visit(t)
		}
	})
}

// Act puts a row's own controls in its last cell, where the web draws them.
func Act(row *screensv1.PageRow, actions ...*screensv1.PageAction) {
	if n := len(row.GetCells()); n > 0 {
		row.Cells[n-1].Actions = append(row.Cells[n-1].Actions, actions...)
	}
}

// Button is a control that opens a drawer at a path.
func Button(label, path string, primary bool) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "button", Label: label, Primary: primary, Enabled: true, Href: path, Drawer: true}
}

// Menu is a row's control that opens a drawer at a path.
func Menu(label, path string) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "menu", Label: label, Enabled: true, Href: path, Drawer: true}
}

// Confirm is the drawer of an action the web makes with one button: what it
// does, and the button.
func Confirm(title, subtitle, text, submit string) func(*Call) (*screensv1.PageDrawer, error) {
	return func(*Call) (*screensv1.PageDrawer, error) { return Form(title, subtitle, submit, Line(text)), nil }
}

// Write runs one statement in a transaction of its own: the pool's own
// transactions read.
func Write(ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}
