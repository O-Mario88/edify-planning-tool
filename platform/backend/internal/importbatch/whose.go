package importbatch

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// countryField is the country a school file is uploaded for.
const countryField = "country"

// Country is one a file can be said to be for.
type Country struct{ Code, Name string }

// Countries lists the countries Edify is open in; nil where this copy stands
// alone.
type Countries func(ctx context.Context) []Country

// choices are the countries the upload offers: this copy's own first, since
// it is the only one a file can be saved in here, then the others.
func (list Countries) choices(ctx context.Context) []Country {
	out := []Country{{homecountry.Code, homecountry.Name}}
	if list == nil {
		return out
	}
	for _, c := range list(ctx) {
		if c.Code != homecountry.Code {
			out = append(out, c)
		}
	}
	return out
}

func (list Countries) field(ctx context.Context) *screensv1.DrawerField {
	f := &screensv1.DrawerField{Name: countryField, Label: "Country", Kind: "select", Required: true,
		Help:    "Only this country's schools are accepted. A file that holds another country's schools is rejected.",
		Options: []*screensv1.DrawerOption{{Label: "Choose the country"}}}
	for _, c := range list.choices(ctx) {
		f.Options = append(f.Options, &screensv1.DrawerOption{Value: c.Code, Label: c.Name})
	}
	return f
}

// chosen refuses a file for any country but this copy's own: each country's
// schools are kept in its own database.
func (list Countries) chosen(ctx context.Context, code string) error {
	switch code {
	case "":
		return desk.Refuse("Choose the country these schools are in.")
	case homecountry.Code:
		return nil
	}
	for _, c := range list.choices(ctx) {
		if c.Code == code {
			return desk.Refuse("You are signed in to %s, so only %s's schools can be uploaded here. To upload %s's schools, sign out, choose \"Sign in to another country\", and sign in to %s.",
				homecountry.Name, homecountry.Name, c.Name, c.Name)
		}
	}
	return desk.Refuse("Choose a country from the list.")
}

// homeNames are what a file's Country column may call this country.
func homeNames(c *desk.Call) (map[string]bool, error) {
	also, err := desk.Column[string](c, `SELECT a.alias FROM country_registry.country_alias a JOIN country_registry.country k ON k.id = a.country_id WHERE k.code = $1`, homecountry.Code)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{key(homecountry.Code): true, key(homecountry.Name): true}
	for _, name := range also {
		out[key(name)] = true
	}
	return out, nil
}

var (
	phoneParts = regexp.MustCompile(`[/,;|&\n]|\bor\b`)
	notDigits  = regexp.MustCompile(`[^0-9]`)
)

// foreignPhone says whether a cell holds telephone numbers and every one of
// them carries another country's code.
func foreignPhone(cell, home string) bool {
	found := false
	for _, part := range phoneParts.Split(cell, -1) {
		part = strings.TrimSpace(part)
		digits := notDigits.ReplaceAllString(part, "")
		if digits == "" {
			continue
		}
		abroad := false
		switch {
		case strings.HasPrefix(part, "+"):
			abroad = !strings.HasPrefix(digits, home)
		case strings.HasPrefix(digits, "00"):
			abroad = !strings.HasPrefix(digits[2:], home)
		case digits[0] != '0' && len(digits) >= 11:
			// A spreadsheet drops the plus sign of a number it reads as one.
			abroad = !strings.HasPrefix(digits, home)
		}
		if !abroad {
			return false
		}
		found = true
	}
	return found
}

// clue is what a row says about the country its school is in.
type clue struct {
	// why the row is left out, or empty.
	why string
	// here and abroad: something in the row places it in this country, or
	// outside it.
	here, abroad bool
}

// whose reads a row's clues: its Country, then its places, then its phone.
func whose(s sheet, r sourceRow, g *ground, names map[string]bool) clue {
	said, district, sub, phone := s.cell(r, "country"), s.cell(r, "district"), s.cell(r, "sub_county"), s.cell(r, "phone")
	if said != "" && !names[key(said)] {
		return clue{abroad: true, why: fmt.Sprintf("Its Country is '%s', not %s", said, homecountry.Name)}
	}
	at, _, unsure := g.find(district, sub)
	placed := at != nil || len(unsure) > 0
	switch {
	case district != "" && at == nil:
		return clue{abroad: true, why: fmt.Sprintf("District '%s' is not in %s", district, homecountry.Name)}
	case said != "":
		return clue{here: true}
	case foreignPhone(phone, strings.TrimPrefix(homecountry.DialCode, "+")):
		return clue{abroad: true, why: fmt.Sprintf("Phone '%s' is another country's number. If the school is in %s, write %s in a Country column", phone, homecountry.Name, homecountry.Name)}
	case sub != "" && !placed:
		// A sub-county missing from the list is common, so by itself it only
		// counts when nothing in the file is known here.
		return clue{abroad: true}
	}
	return clue{here: placed}
}

// abroad refuses a file of another country's schools: one that names another
// country on any row, or one where every row that says where it is says it is
// elsewhere. Otherwise it answers why each row is left out, by its line.
func abroad(s sheet, g *ground, names map[string]bool) (map[int]string, error) {
	out := map[int]string{}
	var others, places []string
	named, here, away := 0, 0, 0
	first := 0
	for _, r := range s.rows {
		c := whose(s, r, g, names)
		if c.why != "" {
			out[r.line] = c.why
		}
		if said := s.cell(r, "country"); said != "" && !names[key(said)] {
			named++
			if first == 0 {
				first = r.line
			}
			if !slices.ContainsFunc(others, func(o string) bool { return key(o) == key(said) }) {
				others = append(others, said)
			}
		}
		switch {
		case c.here:
			here++
		case c.abroad:
			away++
			place := s.cell(r, "district")
			if place == "" {
				place = s.cell(r, "sub_county")
			}
			if place != "" && !slices.Contains(places, place) {
				places = append(places, place)
			}
		}
	}
	if named > 0 {
		return nil, desk.Refuse("This file was rejected: %s a country other than %s (%s). The first is row %d. Nothing was saved. Remove those rows, or upload them in their own country.",
			plural(named, "row names", "rows name"), homecountry.Name, some(others), first)
	}
	if away > 0 && here == 0 {
		why := "The phone numbers are another country's"
		if len(places) > 0 {
			why = fmt.Sprintf("None of its places are in %s (%s)", homecountry.Name, some(places))
		}
		return nil, desk.Refuse("This file was rejected because it looks like another country's schools. %s. Nothing was saved. If these schools are in %s, correct the file and upload it again.",
			why, homecountry.Name)
	}
	return out, nil
}

// some is the first few of a list.
func some(list []string) string {
	const most = 3
	short := make([]string, 0, most)
	for _, x := range list[:min(most, len(list))] {
		short = append(short, clip(x, 60))
	}
	words := strings.Join(short, ", ")
	if len(list) > most {
		words += fmt.Sprintf(" and %d more", len(list)-most)
	}
	return words
}
