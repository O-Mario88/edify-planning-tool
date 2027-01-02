package pddesk

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
)

// The Staff Development Fund form as a PDF, drawn where the paper form has
// each box (apps/professional_development/sdf_form.py). Places are points
// from the top left of an A4 page.

//go:embed logo.png
var logoPNG []byte

const (
	pageWide, pageTall = 595.28, 841.89

	sans, sansBold, serif, serifItalic, serifBold = "F1", "F2", "F3", "F4", "F5"

	ink, titleBlue, band, signing, edge = "0.098 0.098 0.098", "0.282 0.424 0.549", "0.647 0.706 0.765", "0.157 0.235 0.431", "0.353 0.353 0.353"
)

// The widths of letters 32 to 126, in thousandths of the size.
var sansWide = [95]int{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556,
	556, 556, 278, 278, 584, 584, 584, 556, 1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556, 333, 556, 556, 500, 556, 556, 278, 556,
	556, 222, 222, 500, 222, 833, 556, 556, 556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

var italicWide = [95]int{
	250, 333, 420, 500, 500, 833, 778, 214, 333, 333, 500, 675, 250, 333, 250, 278, 500, 500, 500, 500, 500, 500, 500, 500,
	500, 500, 333, 333, 675, 675, 675, 500, 920, 611, 611, 667, 722, 611, 611, 722, 722, 333, 444, 667, 556, 833, 667, 722,
	611, 722, 611, 500, 556, 722, 611, 833, 611, 556, 556, 389, 278, 389, 422, 500, 333, 500, 500, 444, 500, 444, 278, 500,
	500, 278, 278, 444, 278, 722, 500, 500, 500, 500, 389, 389, 278, 500, 444, 667, 444, 444, 389, 400, 275, 400, 541,
}

// signature is one signed box: the name, and the day once signed.
type signature struct{ Name, Day string }

// paper is every box of the form, as text.
type paper struct {
	Name, Position, Manager, Purpose, Start, End, Duration, Title, Impact, Cost, Asked, FY, Decision, Note, Entitlement, Balance string
	Lead, HR, Director, Paid                                                                                                     signature
}

// sheetPDF is the page being drawn.
type sheetPDF struct{ strings.Builder }

// letters is text as the page's fonts hold it: plain punctuation, and a
// question mark for a letter they lack.
func letters(text string) string {
	text = strings.NewReplacer("‘", "'", "’", "'", "“", `"`, "”", `"`, "–", "-", "—", "-", "…", "...", "\r\n", "\n").Replace(text)
	out := make([]byte, 0, len(text))
	for _, l := range text {
		switch {
		case l == '\n', l >= 32 && l < 127, l >= 160 && l < 256:
			out = append(out, byte(l))
		default:
			out = append(out, '?')
		}
	}
	return string(out)
}

// wide is how long text is at a size.
func wide(text, font string, size float64) float64 {
	table, sum := &sansWide, 0
	if font == serifItalic {
		table = &italicWide
	}
	for _, l := range []byte(text) {
		if l >= 32 && l < 127 {
			sum += table[l-32]
		} else {
			sum += 556
		}
	}
	return float64(sum) * size / 1000
}

func (p *sheetPDF) write(x, y float64, text, font, colour string, size float64) {
	text = strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(text)
	_, _ = fmt.Fprintf(p, "BT %s rg /%s %.2f Tf %.2f %.2f Td (%s) Tj ET\n", colour, font, size, x, pageTall-y, text)
}

func (p *sheetPDF) label(x, y, size float64, lines ...string) {
	for i, line := range lines {
		p.write(x, y+float64(i)*13.5, letters(line), serif, ink, size)
	}
}

func (p *sheetPDF) rule(x1, y, x2 float64) {
	_, _ = fmt.Fprintf(p, "%s RG 0.6 w %.2f %.2f m %.2f %.2f l S\n", edge, x1, pageTall-y, x2, pageTall-y)
}

func (p *sheetPDF) heading(x, y float64, text string) {
	p.write(x, y, text, serifBold, ink, 12)
	_, _ = fmt.Fprintf(p, "%s RG 0.6 w %.2f %.2f m %.2f %.2f l S\n", ink, x, pageTall-y-1.5, x+wide(text, serifItalic, 12)*1.06, pageTall-y-1.5)
}

func (p *sheetPDF) frame(x, y, w, h float64) {
	_, _ = fmt.Fprintf(p, "%s RG 0.5 w %.2f %.2f %.2f %.2f re S\n", edge, x, pageTall-y-h, w, h)
}

// box is a field with its value inside, made smaller until it fits.
func (p *sheetPDF) box(x, y, w, h float64, value, font, colour string, size float64) {
	p.frame(x, y, w, h)
	value = strings.ReplaceAll(letters(value), "\n", " ")
	for size > 4 && wide(value, font, size) > w-4 {
		size -= 0.5
	}
	for wide(value, font, size) > w-4 && len(value) > 4 {
		value = strings.TrimSuffix(value, "...")
		value = value[:len(value)-1] + "..."
	}
	if value != "" {
		p.write(x+2.5, y+h/2+size*0.35, value, font, colour, size)
	}
}

func (p *sheetPDF) field(x, y, w, h float64, value string, size float64) {
	p.box(x, y, w, h, value, sans, ink, size)
}

// area is a box of several lines, its letters made smaller until they fit.
func (p *sheetPDF) area(x, y, w, h float64, value string, size float64) {
	p.frame(x, y, w, h)
	value = letters(value)
	lines := wrapped(value, w-5, size)
	for size > 4 && float64(len(lines))*size*1.35 > h-3 {
		size -= 0.5
		lines = wrapped(value, w-5, size)
	}
	for i, line := range lines {
		p.write(x+2.5, y+2+size*(1.35*float64(i)+1), line, sans, ink, size)
	}
}

func wrapped(text string, room, size float64) []string {
	out := []string{}
	for _, part := range strings.Split(text, "\n") {
		line := ""
		for _, word := range strings.Fields(part) {
			next := strings.TrimSpace(line + " " + word)
			if line != "" && wide(next, sans, size) > room {
				out, next = append(out, line), word
			}
			line = next
		}
		out = append(out, line)
	}
	return out
}

func (p *sheetPDF) radio(x, y float64, checked bool) {
	p.circle(x+5, pageTall-y-5, 5, "S")
	if checked {
		p.circle(x+5, pageTall-y-5, 2.6, "f")
	}
}

func (p *sheetPDF) circle(x, y, r float64, how string) {
	k := r * 0.5523
	_, _ = fmt.Fprintf(p, "%s rg %s RG 0.6 w %.2f %.2f m %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c %s\n",
		ink, edge, x+r, y, x+r, y+k, x+k, y+r, x, y+r, x-k, y+r, x-r, y+k, x-r, y, x-r, y-k, x-k, y-r, x, y-r, x+k, y-r, x+r, y-k, x+r, y, how)
}

// signed is a signature box: the name in a hand, once it is signed.
func (p *sheetPDF) signed(x, y, w, h float64, s signature) {
	name := s.Name
	if s.Day == "" {
		name = ""
	}
	p.box(x, y, w, h, name, serifItalic, signing, 10.5)
}

// form draws the page.
func (p *sheetPDF) form(f *paper) {
	_, _ = fmt.Fprintf(p, "%s rg 0 0 15 842 re f\n", band)
	p.write(61, 90, "STAFF DEVELOPMENT FUND REQUEST FORM", sansBold, titleBlue, 13)
	_, _ = fmt.Fprintf(p, "q 96 0 0 %.2f 437 %.2f cm /Logo Do Q\n", 96*123.0/300, pageTall-52-96*123.0/300)
	p.rule(61, 103, 534)
	p.label(75, 118, 9.5, "Please refer to the Staff Development Fund Policy before completing this form.")
	for i, at := range []float64{139, 167, 199} {
		p.label(41, at+14, 11.5, []string{"Full Name", "Position", "Manager"}[i])
		p.field(133, at, 166, 20, []string{f.Name, f.Position, f.Manager}[i], 9.5)
	}
	p.label(317, 151, 9.5, "Please attach a copy of:", "a) the conference and/or training course programme", "and registration forms (including dates, location,",
		"registration fees etc.)", "b) your abstract (optional)")
	p.rule(59, 227, 534)

	p.heading(59, 241, "Details")
	for i, at := range []float64{253, 274, 294, 315, 336} {
		p.label(59, at+12, 9.5, []string{"Purpose for Which Funding is Sought", "Start Date of Proposed Activity", "End Date of Proposed Activity",
			"Duration of Activity", "Title of Course, Conference, Paper"}[i])
		p.field(362, at, 150, 18, []string{f.Purpose, f.Start, f.End, f.Duration, f.Title}[i], 9.5)
	}
	p.label(62, 381, 9.5, "How will this", "course impact your", "work in Edify?")
	p.area(157, 361, 358, 63, f.Impact, 8.5)
	p.rule(61, 427, 534)

	p.heading(61, 446, "Budget")
	for i, at := range []float64{450, 473, 496} {
		p.label(61, at+12, 9.5, []string{"Approximate cost of Activity", "Amount Requested", "What Fiscal Year are the Funds budgeted for?"}[i])
		p.field(379, at, 137, 19, []string{f.Cost, f.Asked, f.FY}[i], 11)
	}
	p.rule(61, 519, 534)

	p.heading(61, 534, "Authorization")
	p.radio(61, 545, f.Decision == "approved")
	p.label(80, 554, 10.5, "Approved, the source of funding is available and I fully support this request form.")
	p.radio(61, 562, f.Decision == "denied")
	p.label(80, 571, 10.5, "Denied, the source of funding is not available. If No, further reasons provided below")
	p.area(82, 582, 398, 50, f.Note, 10)
	p.label(62, 657, 10.5, "Manager Name:")
	p.field(159, 645, 97, 16, f.Lead.Name, 9.5)
	p.label(262, 656, 10.5, "Manager Signature:")
	p.signed(373, 645, 69, 16, f.Lead)
	p.label(453, 657, 10.5, "Date:")
	p.field(490, 645, 45, 16, f.Lead.Day, 7.5)
	p.rule(61, 682, 534)

	p.heading(63, 701, "Office Use Only")
	p.label(63, 722, 10.5, "Staff SDF Entitlement:")
	p.field(180, 711, 66, 16, f.Entitlement, 9.5)
	p.label(286, 721, 10.5, "Balance Due:")
	p.field(379, 711, 54, 16, f.Balance, 9.5)
	p.label(63, 745, 10.5, "Regional HRD Name:")
	p.field(176, 734, 90, 16, f.HR.Name, 9.5)
	p.label(272, 745, 10.5, "Regional HRD Signature:")
	p.signed(401, 734, 73, 16, f.HR)
	p.label(480, 745, 10.5, "Date:")
	p.field(509, 735, 29, 14, f.HR.Day, 5)
	p.label(52, 775, 10.5, "Country Director Name:")
	p.field(178, 764, 90, 16, f.Director.Name, 9.5)
	p.label(276, 773, 10.5, "Country Director Signature:")
	p.signed(418, 763, 72, 16, f.Director)
	p.label(495, 775, 10.5, "Date:")
	p.field(524, 764, 29, 14, f.Director.Day, 5)
	p.rule(61, 797, 534)

	p.label(63, 818, 10.5, "Accounting Authorization:")
	p.signed(184, 807, 165, 17, f.Paid)
	p.label(421, 818, 10.5, "Date:")
	p.field(457, 807, 84, 17, f.Paid.Day, 9.5)
}

// drawn is the finished document.
func drawn(f *paper) ([]byte, error) {
	page := &sheetPDF{}
	page.form(f)
	mark, w, h, err := logoShape()
	if err != nil {
		return nil, err
	}
	font := func(name string) string {
		return "<< /Type /Font /Subtype /Type1 /BaseFont /" + name + " /Encoding /WinAnsiEncoding >>"
	}
	stream := func(dict, body string) string {
		return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(body), body)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Contents 4 0 R /Resources << /Font << /F1 5 0 R /F2 6 0 R /F3 7 0 R /F4 8 0 R /F5 9 0 R >> /XObject << /Logo 10 0 R >> >> >>", pageWide, pageTall),
		stream("", page.String()),
		font("Helvetica"), font("Helvetica-Bold"), font("Times-Roman"), font("Times-Italic"), font("Times-Bold"),
		// One blue dot, stretched, showing through the logo's shape.
		stream("/Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceRGB /BitsPerComponent 8 /SMask 11 0 R", string([]byte{72, 108, 140})),
		stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode", w, h), mark),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	places := make([]int, len(objects))
	for i, body := range objects {
		places[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	at := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, place := range places {
		fmt.Fprintf(&out, "%010d 00000 n \n", place)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, at)
	return out.Bytes(), nil
}

// logoShape is how solid the platform's white logo is at each dot, packed.
func logoShape() (string, int, int, error) {
	picture, err := png.Decode(bytes.NewReader(logoPNG))
	if err != nil {
		return "", 0, 0, fmt.Errorf("pddesk: reading the logo: %w", err)
	}
	size := picture.Bounds()
	shape := image.NewGray(image.Rect(0, 0, size.Dx(), size.Dy()))
	for y := range size.Dy() {
		for x := range size.Dx() {
			_, _, _, solid := picture.At(size.Min.X+x, size.Min.Y+y).RGBA()
			shape.SetGray(x, y, color.Gray{Y: uint8(min(solid>>8, math.MaxUint8))}) //nolint:gosec // At most 255.
		}
	}
	var packed bytes.Buffer
	z := zlib.NewWriter(&packed)
	if _, err := z.Write(shape.Pix); err != nil {
		return "", 0, 0, fmt.Errorf("pddesk: packing the logo: %w", err)
	}
	if err := z.Close(); err != nil {
		return "", 0, 0, fmt.Errorf("pddesk: packing the logo: %w", err)
	}
	return packed.String(), size.Dx(), size.Dy(), nil
}
