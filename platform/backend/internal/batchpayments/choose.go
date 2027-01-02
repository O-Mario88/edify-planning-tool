package batchpayments

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
)

// A payment file holds exactly the ticked payments (the existing page's
// controls audit, F-01): the page's rows are ticked, this form says what they
// come to, and the file checks each again before it is written (Export).

const exportForm = PagePath + "export-drawer"

const (
	advancesKind = "advances"
	partnersKind = "partners"
)

// tables are the two lists with a tick on each row.
func tables(code string, advances, partners []payment) []*screensv1.PageBlock {
	list := func(heading, export, empty, who string, of []payment, name func(payment) string) []*screensv1.PageBlock {
		t := &screensv1.PageTable{Title: heading, EmptyMessage: empty,
			Columns: []*screensv1.PageColumn{{Label: "Payment"}, {Label: "Work"}, {Label: who}, {Label: "Amount", Numeric: true}}}
		for _, p := range of {
			t.Rows = append(t.Rows, &screensv1.PageRow{PickId: p.id, PickLabel: "Select payment " + short(p.id),
				Cells: []*screensv1.PageCell{{Text: "#" + short(p.id), Strong: true}, {Text: kind(p)}, {Text: name(p)}, {Text: budgetpage.In(code, p.amount), Strong: true}}})
		}
		if len(of) > 0 {
			t.HeaderLink = &screensv1.PageLink{Text: fmt.Sprintf("Export all eligible (%d)", len(of)), Href: "?export=" + export}
		}
		return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: t}}}
	}
	return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Segments{Segments: &screensv1.PageSegments{Caption: "Finance", Segments: []*screensv1.PageSegment{
		{Label: fmt.Sprintf("Advances (%d)", len(advances)), Blocks: list("Batch Advances ready for payment file", advancesKind,
			"No pending advances for batch payment.", "School", advances, place)},
		{Label: fmt.Sprintf("Partner Payments (%d)", len(partners)), Blocks: list("Batch Partner Payments ready for payment file", partnersKind,
			"No pending partner payments for batch payout.", "Partner", partners, payee)},
	}}}}}
}

func place(p payment) string {
	if !p.hasSchool {
		return "Cluster-wide"
	}
	return p.school
}

// payee is the partner by name; one with no name left is named by its record.
func payee(p payment) string {
	if p.partnerName != "" {
		return p.partnerName
	}
	return p.partner
}

func selection() *screensv1.PageSelection {
	return &screensv1.PageSelection{Noun: "payments selected",
		Actions: []*screensv1.PageSelectionAction{{Label: "Export selected", Href: exportForm, Param: "ids", Joined: true}}}
}

// ticked is the chosen payments, all of one kind and each still payable.
func (s *Service) ticked(ctx context.Context, p auth.Principal, ids []string) (string, []payment, error) {
	advances, partners, err := s.payable(ctx, p)
	if err != nil {
		return "", nil, err
	}
	of := func(list []payment) (out []payment) {
		for _, x := range list {
			if slices.Contains(ids, x.id) {
				out = append(out, x)
			}
		}
		return out
	}
	fromAdvances, fromPartners := of(advances), of(partners)
	switch {
	case len(ids) == 0:
		return "", nil, desk.Refuse("Tick at least one payment to export, or use Export all eligible.")
	case len(fromAdvances)+len(fromPartners) != len(ids):
		return "", nil, desk.Refuse("Some of these payments are no longer eligible or are outside your reach. Refresh the page and select again.")
	case len(fromAdvances) > 0 && len(fromPartners) > 0:
		return "", nil, desk.Refuse("Advances and partner payments go in separate files. Tick one kind at a time.")
	case len(fromAdvances) > 0:
		return advancesKind, fromAdvances, nil
	}
	return partnersKind, fromPartners, nil
}

// Routes is the form the ticked payments open.
func (s *Service) Routes() []desk.Route {
	chosen := func(c *desk.Call) (string, []payment, []string, error) {
		ids := []string{}
		for _, id := range strings.Split(c.Query.Get("ids"), ",") {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		of, list, err := s.ticked(c, c.Person, ids)
		if err == nil && !pageaccess.CanOpen(c.Person.RoleKey(), false, PagePath+"?export="+of) {
			err = desk.Refuse("Your role does not include payment files.")
		}
		return of, list, ids, err
	}
	return []desk.Route{{Path: strings.TrimSuffix(exportForm, "/"), Gate: PagePath, Own: true,
		Drawer: func(c *desk.Call) (*screensv1.PageDrawer, error) {
			of, list, _, err := chosen(c)
			if err != nil {
				return nil, err
			}
			code, total, lines := budgetpage.CurrencyCode(c.Person.Country), int64(0), []string{}
			for _, x := range list {
				name := place(x)
				if of == partnersKind {
					name = payee(x)
				}
				total += x.amount
				lines = append(lines, "#"+short(x.id)+" · "+name, budgetpage.In(code, x.amount))
			}
			payments := "payments"
			if len(list) == 1 {
				payments = "payment"
			}
			return desk.Form("Export selected payments", "The payment file holds exactly these payments", "Download payment file",
				desk.Facts("Selected", fmt.Sprintf("%d %s", len(list), payments), "Total", budgetpage.In(code, total)), desk.Lines(lines...)), nil
		},
		Save: func(c *desk.Call) (desk.Answer, error) {
			of, _, ids, err := chosen(c)
			if err != nil {
				return desk.Answer{}, err
			}
			file := url.Values{"export": {of}, "scope": {"selected"}, "activity_ids": ids}
			return desk.Answer{Message: "Your file is downloading.", Redirect: strings.TrimSuffix(PagePath, "/") + "?" + file.Encode()}, nil
		}}}
}
