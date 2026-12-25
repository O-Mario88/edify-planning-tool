// Package formpdf joins the pages of one uploaded form into one PDF, as
// apps.evidence.pages does: a photo becomes one upright A4 page with
// margins, and a PDF gives every page it has. It uses the standard library
// alone, so it reads JPEG and PNG photos and unencrypted PDFs; the web form
// turns a WebP photo into a JPEG before it is sent.
package formpdf

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// MaxPages is the most pages one upload may carry, and MergedMaxSize the
// merged file's ceiling.
const (
	MaxPages      = 20
	MergedMaxSize = 25 << 20
)

// Source is one file of the form.
type Source struct {
	Name string
	Body []byte
}

// Refusal is why the files cannot be joined, for the person who sent them.
type Refusal struct{ Message string }

func (r *Refusal) Error() string { return r.Message }

func refuse(format string, args ...any) error { return &Refusal{fmt.Sprintf(format, args...)} }

func (s Source) isPDF() bool {
	return strings.HasSuffix(strings.ToLower(s.Name), ".pdf") || bytes.HasPrefix(s.Body, []byte("%PDF"))
}

// Merge is one PDF of the files' pages in order, and how many pages it has.
// More than limit pages is refused.
func Merge(files []Source, limit int) ([]byte, int, error) {
	w := &writer{}
	w.out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	w.places = make([]int, 2) // 1 is the catalogue, 2 the page tree
	for _, file := range files {
		called := file.Name
		if called == "" {
			called = "file"
		}
		if file.isPDF() {
			r, err := open(file.Body)
			if errors.Is(err, errLocked) {
				return nil, 0, refuse("%s is password-protected; upload it without a password.", called)
			}
			if err != nil || r.trailer["Root"] == nil {
				return nil, 0, refuse("%s could not be read as a PDF.", called)
			}
			pages := r.pages(limit - len(w.pages) + 1)
			if len(pages) == 0 {
				return nil, 0, refuse("%s could not be read as a PDF.", called)
			}
			if len(w.pages)+len(pages) <= limit {
				w.copy(r, pages)
				continue
			}
		} else if len(w.pages) < limit {
			body, wide, high, err := drawn(file.Body)
			if err != nil {
				return nil, 0, refuse("%s could not be read as a photo.", called)
			}
			w.photo(body, wide, high)
			continue
		}
		return nil, 0, refuse("One form holds at most %d pages; this one has more.", limit)
	}
	if len(w.pages) == 0 {
		return nil, 0, refuse("None of these files has a page to upload.")
	}
	return w.finish(), len(w.pages), nil
}

type writer struct {
	out bytes.Buffer
	// places[i] is where object i+1 starts.
	places []int
	pages  []int
}

func (w *writer) reserve() int {
	w.places = append(w.places, 0)
	return len(w.places)
}

func (w *writer) put(num int, v any, at func(ref) string) {
	w.places[num-1] = w.out.Len()
	fmt.Fprintf(&w.out, "%d 0 obj\n", num)
	write(&w.out, v, at)
	w.out.WriteString("\nendobj\n")
}

func same(r ref) string { return fmt.Sprintf("%d 0 R", r.num) }

func (w *writer) photo(body []byte, wide, high int) {
	number := func(f string, args ...any) raw { return raw(fmt.Sprintf(f, args...)) }
	picture, content, sheet := w.reserve(), w.reserve(), w.reserve()
	w.put(picture, stream{dict{
		"Type": name("XObject"), "Subtype": name("Image"), "Width": number("%d", wide), "Height": number("%d", high),
		"ColorSpace": name("DeviceRGB"), "BitsPerComponent": raw("8"), "Filter": name("DCTDecode"),
	}, body}, same)
	pw, ph := float64(wide)*72/dpi, float64(high)*72/dpi
	w.put(content, stream{dict{}, fmt.Appendf(nil, "q %.2f 0 0 %.2f 0 0 cm /Page Do Q", pw, ph)}, same)
	w.put(sheet, dict{
		"Type": name("Page"), "Parent": ref{num: 2}, "Contents": ref{num: content},
		"MediaBox":  array{raw("0"), raw("0"), number("%.2f", pw), number("%.2f", ph)},
		"Resources": dict{"XObject": dict{"Page": ref{num: picture}}},
	}, same)
	w.pages = append(w.pages, sheet)
}

// copy brings the pages and everything they use from r under new numbers.
func (w *writer) copy(r *reader, pages []page) {
	named := map[int]int{}
	var waiting []int
	sheets := make([]int, len(pages))
	for i, p := range pages {
		sheets[i] = w.reserve()
		if p.num > 0 {
			named[p.num] = sheets[i]
		}
	}
	at := func(old ref) string {
		num, known := named[old.num]
		if !known {
			v := r.fetch(old.num)
			// The page tree of the file it came from stays behind.
			if d, is := v.(dict); is && (d["Type"] == name("Pages") || d["Type"] == name("Catalog")) || v == nil {
				return "null"
			}
			num = w.reserve()
			named[old.num] = num
			waiting = append(waiting, old.num)
		}
		return fmt.Sprintf("%d 0 R", num)
	}
	for i, p := range pages {
		sheet := make(dict, len(p.dict))
		for k, v := range p.dict {
			sheet[k] = v
		}
		// These name places in a document the page has left.
		for _, k := range []name{"Parent", "StructParents", "B"} {
			delete(sheet, k)
		}
		sheet["Type"] = name("Page")
		if sheet["MediaBox"] == nil {
			sheet["MediaBox"] = array{raw("0"), raw("0"), raw("612"), raw("792")}
		}
		sheet["Parent"] = ref{num: -1}
		w.put(sheets[i], sheet, func(old ref) string {
			if old.num == -1 {
				return "2 0 R"
			}
			return at(old)
		})
		w.pages = append(w.pages, sheets[i])
	}
	for len(waiting) > 0 {
		old := waiting[0]
		waiting = waiting[1:]
		w.put(named[old], r.fetch(old), at)
	}
}

func (w *writer) finish() []byte {
	kids := make(array, len(w.pages))
	for i, num := range w.pages {
		kids[i] = ref{num: num}
	}
	w.put(1, dict{"Type": name("Catalog"), "Pages": ref{num: 2}}, same)
	w.put(2, dict{"Type": name("Pages"), "Kids": kids, "Count": raw(fmt.Sprint(len(kids)))}, same)
	index := w.out.Len()
	fmt.Fprintf(&w.out, "xref\n0 %d\n0000000000 65535 f \n", len(w.places)+1)
	for _, at := range w.places {
		fmt.Fprintf(&w.out, "%010d 00000 n \n", at)
	}
	fmt.Fprintf(&w.out, "trailer\n<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(w.places)+1, index)
	return w.out.Bytes()
}

func sortedKeys(d dict) []name {
	keys := make([]name, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
