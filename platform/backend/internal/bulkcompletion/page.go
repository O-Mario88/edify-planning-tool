package bulkcompletion

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/importbatch"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// Build answers the uploads' pages; every other path is not its own.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	upload, one := kindPath.FindStringSubmatch(path), batchPath.FindStringSubmatch(path)
	switch {
	case upload == nil && one == nil:
		return nil, false, nil
	case !may(p):
		return nil, true, pagegate.ErrNotAvailable
	case upload != nil:
		page, err := s.upload(ctx, p, kindOf(upload[1]), query)
		return page, true, err
	}
	page, err := s.batch(ctx, p, one[1], query)
	return page, true, err
}

func filter(name, label, value string, options [][2]string) *screensv1.PageFilter {
	f := &screensv1.PageFilter{Name: name, Label: label, Value: value}
	for _, o := range options {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: o[0], Label: o[1]})
	}
	return f
}

func (s *Service) upload(ctx context.Context, p auth.Principal, k *kind, query url.Values) (*screensv1.GetPageResponse, error) {
	during, wrong := readPeriod(query, s.today())
	if wrong != nil {
		during, _ = readPeriod(url.Values{}, s.today())
	}
	f := readFilters(query, k)
	where, args, scope, err := s.lens(ctx, p, k, during)
	if err != nil {
		return nil, err
	}
	offered, err := s.choices(ctx, k, where, args, scope)
	if err != nil {
		return nil, err
	}
	narrowed, given := f.narrow(where, args)
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*)`+workFrom+narrowed, given...).Scan(&n); err != nil {
		return nil, fmt.Errorf("bulkcompletion: counting the planned work: %w", err)
	}
	header := &screensv1.PageHeader{Eyebrow: "Upload Center", BackLabel: "Upload Center", BackHref: "/uploads", Title: k.title,
		Description: "Export the " + k.noun + " already planned for a period, fill in what was done, and upload the file back. Each line completes the exact activity it names. " +
			"Nothing is completed until you confirm the preview."}
	blocks := []*screensv1.PageBlock{pagedraw.Card("1. Choose the planned "+k.noun, "", pagedraw.Text("Pick the period they were scheduled in, on the financial calendar "+
		"(1 October to 30 September; Q1 is October to December), and narrow it if you need to. Open work is listed unless you include completed work to reconcile.", ""))}
	if wrong != nil {
		blocks = append(blocks, pagedraw.Card("", "", pagedraw.Text(wrong.Error()+" Showing "+during.label+" instead.", "alert")))
	}
	blocks = append(blocks, s.filters(k, during, f, offered))
	if during.kind == "range" {
		blocks = append(blocks, pagedraw.Form(&screensv1.PageForm{Title: "Dates", Key: dateForm, SubmitLabel: "Show these dates", Items: []*screensv1.PageFormItem{
			pagedraw.Field(&screensv1.DrawerField{Name: "start", Label: "From", Kind: "date", Required: true, Value: during.start.Format(time.DateOnly)}),
			pagedraw.Field(&screensv1.DrawerField{Name: "end", Label: "To", Kind: "date", Required: true, Value: during.end.Format(time.DateOnly)})}}))
	}
	blocks = append(blocks, exportCard(k, during, f, n), pagedraw.Form(&screensv1.PageForm{Title: "3. Upload the completed file", Key: fileForm, SubmitLabel: "Upload and preview",
		Text: "Required columns: " + strings.Join(k.headings(), ", ") + ". Headings may be in any case or order and every other column is ignored. Next you see which lines " +
			"will complete, which already are, which were left blank, and any missing IDs or invalid dates.",
		Items: []*screensv1.PageFormItem{pagedraw.Field(&screensv1.DrawerField{Name: fileForm, Label: "Completed file", Kind: "file", Required: true,
			Help: "Excel (.xlsx) or CSV, up to " + strconv.Itoa(mostRows) + " lines and 5 MB."})}}))
	recent, err := s.recent(ctx, p, k)
	if err != nil {
		return nil, err
	}
	page := pagedraw.Page(Path+"/"+k.key, header, append(blocks, recent)...)
	return page, nil
}

func (s *Service) filters(k *kind, during period, f filters, offered choices) *screensv1.PageBlock {
	all := func(words string, list [][2]string, chosen string) [][2]string {
		out := append([][2]string{{"", words}}, list...)
		if chosen != "" && !slices.ContainsFunc(list, func(o [2]string) bool { return o[0] == chosen }) {
			out = append(out, [2]string{chosen, "Chosen before (nothing in this period)"})
		}
		return out
	}
	out := &screensv1.PageFilters{Hidden: map[string]string{"start": during.start.Format(time.DateOnly), "end": during.end.Format(time.DateOnly)},
		Filters: []*screensv1.PageFilter{filter("period", "Period", during.kind, periodKinds)}}
	add := func(x *screensv1.PageFilter) { out.Filters = append(out.Filters, x) }
	if during.kind == "range" {
		out.Hidden["fy"] = during.fy
	} else {
		var years [][2]string
		for _, y := range schooldirectory.FYOptions(s.now()) {
			years = append(years, [2]string{y, "FY " + y})
		}
		add(filter("fy", "Financial year", during.fy, years))
	}
	switch during.kind {
	case "month":
		var months [][2]string
		for i := range 12 {
			m := (i+9)%12 + 1
			months = append(months, [2]string{strconv.Itoa(m), time.Month(m).String()})
		}
		add(filter("month", "Month", strconv.Itoa(during.month), months))
	case "quarter":
		var list [][2]string
		for _, q := range quarters {
			list = append(list, [2]string{q, q})
		}
		add(filter("quarter", "Quarter", during.quarter, list))
	}
	add(filter("staff", "Staff member", f.staff, all("All staff", offered.staff, f.staff)))
	add(filter("lead", "Program Lead", f.lead, all("All Program Leads", offered.leads, f.lead)))
	add(filter("district", "District", f.district, all("All districts", offered.districts, f.district)))
	add(filter("type", "Activity type", f.activity, all("All "+k.noun, offered.types, "")))
	which := ""
	if f.completed {
		which = "1"
	}
	add(filter("completed", "Work listed", which, [][2]string{{"", "Open only"}, {"1", "Completed too"}}))
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: out}}
}

func exportCard(k *kind, during period, f filters, n int) *screensv1.PageBlock {
	words := strconv.Itoa(n) + " planned " + k.noun + " in " + during.label
	if n == 1 {
		words = "1 planned " + strings.TrimSuffix(k.noun, "s") + " in " + during.label
	}
	if f.completed {
		words += ", completed included"
	}
	items := []*screensv1.PagePanelItem{pagedraw.Text(words+".", "")}
	if n > mostExported {
		items = append(items, pagedraw.Text("The file holds the first "+strconv.Itoa(mostExported)+"; choose a shorter period or a filter to export the rest.", "caution"))
	}
	if n > 0 {
		items = append(items, pagedraw.Links("Export planned "+k.noun, Path+"/"+k.key+"/template?"+f.add(during.query()).Encode()))
	}
	return pagedraw.Card("2. Export the planned "+k.noun, "", append(items, pagedraw.Text(k.note, ""))...)
}

func (s *Service) recent(ctx context.Context, p auth.Principal, k *kind) (*screensv1.PageBlock, error) {
	where, args, err := importbatch.Visible(ctx, s.db, p, s.now(), k.key)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, batchSQL+`b.kind = $1`+where+` ORDER BY b.created_at DESC LIMIT 10`, args...)
	if err != nil {
		return nil, fmt.Errorf("bulkcompletion: recent uploads: %w", err)
	}
	list, err := pgx.CollectRows(rows, scanBatch)
	if err != nil {
		return nil, fmt.Errorf("bulkcompletion: recent uploads: %w", err)
	}
	table := pagedraw.Table("Recent uploads", "No uploads yet.", "File", "Uploaded", "Status", "Lines")
	for _, b := range list {
		row := pagedraw.Row(b.file, b.at.In(s.zone).Format(stamp), batchWords[b.status], strconv.Itoa(b.total))
		row.Cells[0].Href = b.path()
		table.Rows = append(table.Rows, row)
	}
	return pagedraw.Block(table), nil
}

// sections are a batch's lines in reading order.
var sections = []struct {
	key, title string
	statuses   []string
}{
	{"ready", "Ready to complete", []string{ready, merged}}, {"completed", "Completed", []string{completed}},
	{"skipped", "Already completed", []string{already}}, {"duplicates", "Duplicates in this file", []string{duplicate}},
	{"not_filled", "Left blank", []string{notFilled}}, {"review", "Needs review", []string{review}},
	{"invalid", "Invalid or unmatched", []string{invalid}}, {"failed", "Not completed", []string{failed}},
}

func (s *Service) batch(ctx context.Context, p auth.Principal, id string, query url.Values) (*screensv1.GetPageResponse, error) {
	b, err := readBatch(ctx, s.db, p, s.now(), id)
	if err != nil {
		return nil, err
	}
	n, err := count(ctx, s.db, b.id)
	if err != nil {
		return nil, err
	}
	when := func(t time.Time) string { return t.In(s.zone).Format(stamp) }
	header := &screensv1.PageHeader{Eyebrow: "Upload Center", BackLabel: b.kind.title, BackHref: Path + "/" + b.kind.key, Title: b.file,
		Description: b.kind.title + ", uploaded " + when(b.at), Badges: []*screensv1.PageBadge{{Text: batchWords[b.status]}}}
	if b.finished != nil {
		header.Description += ", completed " + when(*b.finished)
	}
	var blocks []*screensv1.PageBlock
	say := func(title, words, tone string, more ...*screensv1.PagePanelItem) {
		blocks = append(blocks, pagedraw.Card(title, "", append([]*screensv1.PagePanelItem{pagedraw.Text(words, tone)}, more...)...))
	}
	switch b.status {
	case staged:
		header.Title = "Preview: " + b.file
		if n.ready() > 0 {
			header.Actions = append(header.Actions, desk.Button("Confirm bulk completion ("+strconv.Itoa(n.ready())+")", b.path()+"/confirm", true))
		}
		header.Actions = append(header.Actions, desk.Button("Cancel upload", b.path()+"/cancel", false))
		if n.ready() == 0 {
			say("No line can be completed", "Each line's note below says why. Put the file right and upload it again.", "caution")
			break
		}
		say("Nothing is completed yet", "Only the ready lines are completed when you confirm. The others stay as they are; put them right and upload them again, or complete them from their drawers.", "")
	case applying, queued:
		words := fmt.Sprintf("%d done, %d still to go. You will be notified when it is finished.", n[completed], n.ready())
		if b.stalled(s.now()) {
			header.Actions = append(header.Actions, desk.Button("Continue ("+strconv.Itoa(n.ready())+" left)", b.path()+"/confirm", true))
			words = fmt.Sprintf("It stopped with %d done and %d still to go. Continue to complete the rest; nothing is completed twice.", n[completed], n.ready())
		}
		say("Completing", words, "caution", pagedraw.Links("Check the progress", b.path()))
	}
	if n[review]+n[invalid]+n[failed]+n[already]+n[duplicate] > 0 {
		header.Actions = append(header.Actions, &screensv1.PageAction{Key: "report", Label: "Download error report", Enabled: true, Download: true, Href: b.path() + "/report"})
	}
	var earlier time.Time
	err = s.db.QueryRow(ctx, `SELECT created_at FROM bulk_completion_batch WHERE file_sha256 = $1 AND created_at < $2 AND id <> $3 ORDER BY created_at DESC LIMIT 1`,
		b.sha, b.at, b.id).Scan(&earlier)
	switch {
	case err == nil:
		say("This file was uploaded before", "It was first sent on "+when(earlier)+". Its lines were checked again: work that upload completed is skipped, so nothing is counted twice.", "caution")
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("bulkcompletion: earlier uploads: %w", err)
	}
	blocks = append(blocks, figures(b, n))
	for _, section := range sections {
		total := 0
		for _, status := range section.statuses {
			total += n[status]
		}
		if total == 0 {
			continue
		}
		table, err := s.lines(ctx, b, section.title, section.statuses, total, query, section.key+"_page")
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, table)
	}
	return pagedraw.Page(b.path(), header, blocks...), nil
}

func figures(b batch, n counts) *screensv1.PageBlock {
	figure := func(label string, value int, tone string) *screensv1.PageMetric {
		if value == 0 {
			tone = ""
		}
		return pagedraw.Metric(label, strconv.Itoa(value), tone)
	}
	out := []*screensv1.PageMetric{figure("Lines uploaded", b.total, "")}
	if b.status == staged || b.status == cancelled {
		out = append(out, figure("Ready to complete", n.ready(), "good"))
	} else {
		out = append(out, figure("Completed", n[completed], "good"))
	}
	out = append(out, figure("Already completed", n[already], ""), figure("Duplicates", n[duplicate], ""), figure("Left blank", n[notFilled], ""),
		figure("Need review", n[review], "caution"), figure("Invalid", n[invalid], "alert"))
	if b.status != staged && b.status != cancelled {
		out = append(out, figure("Not completed", n[failed], "alert"))
	}
	return pagedraw.Strip("", out...)
}

func (s *Service) lines(ctx context.Context, b batch, title string, statuses []string, total int, query url.Values, param string) (*screensv1.PageBlock, error) {
	shown := tablepager.Paginate(total, pagedraw.Rows, query, param)
	rows, err := s.db.Query(ctx, `SELECT row_number, status, message, activity_id, school_code, salesforce_id, completed_on::text FROM bulk_completion_row
 WHERE batch_id = $1 AND status = ANY ($2) ORDER BY row_number, id OFFSET $3 LIMIT $4`, b.id, statuses, shown.Start, pagedraw.Rows)
	if err != nil {
		return nil, fmt.Errorf("bulkcompletion: reading lines: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (l line, err error) {
		err = r.Scan(&l.Number, &l.Status, &l.Message, &l.Activity, &l.School, &l.Salesforce, &l.Day)
		return l, err
	})
	if err != nil {
		return nil, fmt.Errorf("bulkcompletion: reading lines: %w", err)
	}
	var ids []string
	for _, l := range list {
		ids = append(ids, l.Activity)
	}
	labels, err := myplan.StatusLabels(ctx, s.db, ids, s.today())
	if err != nil {
		return nil, err
	}
	table := pagedraw.Table(title, "", "Row", "Activity ID", schoolID.heading, b.kind.own.heading, completedDate.heading, "Status", "Note")
	for _, l := range list {
		day, label := "", labels[l.Activity]
		if l.Day != nil {
			day = *l.Day
		}
		row := pagedraw.Row(strconv.Itoa(l.Number), dash(l.Activity), dash(l.School), dash(l.Salesforce), dash(day), label, dash(l.Message))
		if label == "" {
			row.Cells[5].Text = "Not matched"
		} else {
			row.Cells[1].Href = "/my-plan/" + l.Activity
		}
		row.Cells[5].Badge = true
		table.Rows = append(table.Rows, row)
	}
	table.Pager = shown.Pager
	return pagedraw.Block(table), nil
}
