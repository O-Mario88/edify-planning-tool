package formpdf

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

// aPDF is a small document of pages with a cross-reference table; broken
// leaves the table's address wrong, as a damaged file has it.
func aPDF(pages int, broken bool) []byte {
	var b bytes.Buffer
	at := []int{}
	object := func(body string) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), body)
	}
	b.WriteString("%PDF-1.4\n")
	kids := ""
	for i := range pages {
		kids += fmt.Sprintf("%d 0 R ", 3+2*i)
	}
	object("<< /Type /Catalog /Pages 2 0 R >>")
	object(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d /MediaBox [0 0 200 300] >>", kids, pages))
	for i := range pages {
		object(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /Contents %d 0 R >>", 4+2*i))
		text := fmt.Sprintf("%d 0 0 rg 0 0 50 50 re f", i)
		object(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(text), text))
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, offset := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	if broken {
		start = 7
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, start)
	return b.Bytes()
}

func aPhoto(t *testing.T, format string) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 40, 60))
	for y := range 60 {
		for x := range 40 {
			picture.Set(x, y, color.RGBA{R: uint8(4 * y), G: 80, B: 40, A: 255})
		}
	}
	var b bytes.Buffer
	var err error
	if format == "png" {
		err = png.Encode(&b, picture)
	} else {
		err = jpeg.Encode(&b, picture, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pagesOf(t *testing.T, sources []Source) ([]byte, int) {
	t.Helper()
	body, pages, err := Merge(sources, MaxPages)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if !bytes.HasPrefix(body, []byte("%PDF-")) || !bytes.Contains(body[max(0, len(body)-32):], []byte("%%EOF")) {
		t.Fatalf("the joined file is not a PDF: %.40q", body)
	}
	return body, pages
}

func TestPhotosAndDocumentsJoinIntoOneForm(t *testing.T) {
	body, pages := pagesOf(t, []Source{{Name: "a.pdf", Body: aPDF(2, false)}, {Name: "b.jpg", Body: aPhoto(t, "jpeg")},
		{Name: "c.png", Body: aPhoto(t, "png")}, {Name: "d.pdf", Body: aPDF(1, true)}})
	if pages != 5 {
		t.Fatalf("pages = %d, want 5", pages)
	}
	// What it writes, it can read: a form takes another page later.
	if _, again := pagesOf(t, []Source{{Name: "form.pdf", Body: body}, {Name: "e.jpg", Body: aPhoto(t, "jpeg")}}); again != 6 {
		t.Fatalf("pages after another = %d, want 6", again)
	}
}

func TestAFileThatCannotBeJoinedSaysWhy(t *testing.T) {
	many := Source{Name: "long.pdf", Body: aPDF(MaxPages+1, false)}
	for name, sources := range map[string][]Source{
		"nothing":        nil,
		"not a PDF":      {{Name: "x.pdf", Body: []byte("%PDF-1.4\nnothing here")}},
		"not a photo":    {{Name: "x.webp", Body: []byte("RIFF0000WEBPVP8 ")}},
		"too many pages": {many},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Merge(sources, MaxPages)
			var refused *Refusal
			if !errors.As(err, &refused) || refused.Error() == "" {
				t.Fatalf("Merge = %v, want a refusal", err)
			}
		})
	}
}
