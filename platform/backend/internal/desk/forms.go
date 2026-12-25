package desk

import (
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The drawers' drawings.

// Choices are a field's options, value then words.
type Choices [][2]string

// Has is whether a value is one of the choices.
func (c Choices) Has(v string) bool {
	for _, x := range c {
		if x[0] == v {
			return true
		}
	}
	return false
}

// Label is a value's words, or the value itself (get_FOO_display).
func (c Choices) Label(v string) string {
	for _, x := range c {
		if x[0] == v {
			return x[1]
		}
	}
	return v
}

// Options draws the choices; blank, when it is not empty, is the first.
func (c Choices) Options(blank string) []*screensv1.DrawerOption {
	out := []*screensv1.DrawerOption{}
	if blank != "" {
		out = append(out, &screensv1.DrawerOption{Label: blank})
	}
	for _, x := range c {
		out = append(out, &screensv1.DrawerOption{Value: x[0], Label: x[1]})
	}
	return out
}

// F is a drawer's field.
type F = screensv1.DrawerField

// Item is one part of a drawer.
type Item = screensv1.DrawerItem

// Field draws a field.
func Field(f *F) *Item { return &Item{Kind: &screensv1.DrawerItem_Field{Field: f}} }

// Note is a tinted line: danger, warning, info or success.
func Note(text, tone string) *Item {
	return &Item{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: text, Tone: tone}}}
}

// Line is plain words.
func Line(text string) *Item { return &Item{Kind: &screensv1.DrawerItem_Text{Text: text}} }

// Link is a link beside the form: another drawer, or, under /api/, a file.
func Link(text, href string) *Item {
	return &Item{Kind: &screensv1.DrawerItem_Block{Block: &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{
		Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
			Links: []*screensv1.PageLink{{Text: text, Href: href}}}}}}}}}}}
}

// Heading is a part's title.
func Heading(text string) *Item { return &Item{Kind: &screensv1.DrawerItem_Heading{Heading: text}} }

func pairs(list []string) *screensv1.PageFacts {
	f := &screensv1.PageFacts{}
	for i := 0; i+1 < len(list); i += 2 {
		value := list[i+1]
		if value == "" {
			value = "—"
		}
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: list[i], Value: value})
	}
	return f
}

// Facts are figures as a definition list, label then value.
func Facts(list ...string) *Item { return &Item{Kind: &screensv1.DrawerItem_Facts{Facts: pairs(list)}} }

// Lines are figures as lines, label then value.
func Lines(list ...string) *Item { return &Item{Kind: &screensv1.DrawerItem_Lines{Lines: pairs(list)}} }

// Form is a drawer that saves.
func Form(title, subtitle, submit string, items ...*Item) *screensv1.PageDrawer {
	d := &screensv1.PageDrawer{Title: title, Subtitle: subtitle, Items: items, CanSubmit: true, SubmitLabel: submit, CancelLabel: "Cancel"}
	for _, i := range items {
		if i.GetField().GetRequired() {
			d.HasRequired = true
		}
	}
	return d
}

// Informs is a drawer that only says something.
func Informs(title, subtitle string, items ...*Item) *screensv1.PageDrawer {
	return &screensv1.PageDrawer{Title: title, Subtitle: subtitle, Items: items, CancelLabel: "Close"}
}

// Select, Area, Input and Day are the usual fields.
func Select(name, label, value string, required bool, options []*screensv1.DrawerOption) *Item {
	return Field(&F{Name: name, Label: label, Kind: "select", Value: value, Required: required, Options: options})
}

// Area is a text area; most is its length, 0 for none.
func Area(name, label, value string, required bool, most int32, placeholder string) *Item {
	f := &F{Name: name, Label: label, Kind: "textarea", Value: value, Required: required, Placeholder: placeholder}
	if most > 0 {
		f.MaxLength = &most
	}
	return Field(f)
}

// Input is a one-line field of a kind: text, number, tel or email.
func Input(kind, name, label, value string, required bool) *Item {
	return Field(&F{Name: name, Label: label, Kind: kind, Value: value, Required: required})
}

// Day is a date field.
func Day(name, label, value string, required bool, help string) *Item {
	return Field(&F{Name: name, Label: label, Kind: "date", Value: value, Required: required, Help: help})
}

// Tick is a checkbox.
func Tick(name, label string, on bool, help string) *Item {
	f := &F{Name: name, Label: label, Kind: "checkbox", Help: help}
	if on {
		f.Value = "true"
	}
	return Field(f)
}

// Checks is a checklist.
func Checks(name, label string, ticked []string, options []*screensv1.DrawerOption) *Item {
	return Field(&F{Name: name, Label: label, Kind: "checklist", Value: strings.Join(ticked, ","), Options: options})
}

// ISODay is a day a form sent, or false.
func ISODay(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	return t, err == nil
}

// DayText is a day as the pages write it ("4 Dec 2026"); — for none.
func DayText(t *time.Time) string {
	if t == nil {
		return "—"
	}
	return t.Format("2 Jan 2006")
}

// Thousands writes a whole figure with its commas (intcomma).
func Thousands(n int64) string {
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	s := ""
	for n >= 1000 {
		part := n % 1000
		n /= 1000
		s = "," + string([]byte{byte('0' + part/100), byte('0' + part/10%10), byte('0' + part%10)}) + s
	}
	return sign + strconv.FormatInt(n, 10) + s
}

// Upper1 is capfirst.
func Upper1(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
