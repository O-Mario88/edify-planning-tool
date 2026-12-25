package formpdf

import (
	"bytes"
	"errors"
	"regexp"
	"slices"
	"strconv"
)

// errLocked is a PDF that needs a password.
var errLocked = errors.New("formpdf: the PDF is encrypted")

// place is where an object is: an offset in the file, or an index inside an
// object stream.
type place struct {
	offset     int
	holder, at int
	packed     bool
}

type reader struct {
	src     []byte
	places  map[int]place
	trailer dict
	read    map[int]any
	packs   map[int][]any
	reading map[int]bool
}

// open reads the PDF's index: its cross-reference tables or streams, or,
// where those are damaged, every object found by looking through the file.
func open(src []byte) (*reader, error) {
	r := &reader{src: src}
	r.reset()
	if err := r.index(); err != nil || len(r.pages(1)) == 0 {
		r.reset()
		r.search()
	}
	if r.trailer["Encrypt"] != nil {
		return nil, errLocked
	}
	return r, nil
}

func (r *reader) reset() {
	r.places, r.trailer = map[int]place{}, dict{}
	r.read, r.packs, r.reading = map[int]any{}, map[int][]any{}, map[int]bool{}
}

var startxref = []byte("startxref")

func (r *reader) index() error {
	tail := bytes.LastIndex(r.src, startxref)
	if tail < 0 {
		return broken("no cross-reference")
	}
	p := &parser{src: r.src, pos: tail + len(startxref)}
	next, ok := p.integer()
	seen := map[int]bool{}
	for ok && !seen[next] {
		seen[next] = true
		if next < 0 || next >= len(r.src) {
			return broken("a cross-reference outside the file")
		}
		found, err := r.section(next)
		if err != nil {
			return err
		}
		for k, v := range found {
			if _, have := r.trailer[k]; !have {
				r.trailer[k] = v
			}
		}
		if hybrid, has := intOf(found["XRefStm"]); has && hybrid > 0 && hybrid < len(r.src) {
			if _, err := r.section(hybrid); err != nil {
				return err
			}
		}
		next, ok = intOf(found["Prev"])
	}
	return nil
}

func (r *reader) section(at int) (dict, error) {
	p := &parser{src: r.src, pos: at}
	if !p.keyword("xref") {
		return r.sectionStream(at)
	}
	for {
		if p.keyword("trailer") {
			v, err := p.object(0)
			if err != nil {
				return nil, err
			}
			d, ok := v.(dict)
			if !ok {
				return nil, broken("no trailer")
			}
			return d, nil
		}
		first, ok1 := p.integer()
		count, ok2 := p.integer()
		if !ok1 || !ok2 || count < 0 {
			return nil, broken("a damaged cross-reference")
		}
		for i := range count {
			offset, ok1 := p.integer()
			_, ok2 := p.integer()
			p.skip()
			kind := p.word()
			if !ok1 || !ok2 {
				return nil, broken("a damaged cross-reference")
			}
			if kind == "n" {
				r.put(first+i, place{offset: offset})
			} else {
				r.put(first+i, place{offset: -1})
			}
		}
	}
}

// put keeps the newest section's word on an object.
func (r *reader) put(num int, at place) {
	if _, have := r.places[num]; !have {
		r.places[num] = at
	}
}

func (r *reader) sectionStream(at int) (dict, error) {
	_, v, err := r.indirect(at)
	if err != nil {
		return nil, err
	}
	s, ok := v.(stream)
	if !ok || s.dict["Type"] != name("XRef") {
		return nil, broken("no cross-reference where one is named")
	}
	data, err := inflated(s, r.resolve)
	if err != nil {
		return nil, err
	}
	var w [3]int
	widths, _ := s.dict["W"].(array)
	if len(widths) != 3 {
		return nil, broken("a damaged cross-reference stream")
	}
	total := 0
	for i := range w {
		n, ok := intOf(widths[i])
		if !ok || n < 0 || n > 8 {
			return nil, broken("a damaged cross-reference stream")
		}
		w[i], total = n, total+n
	}
	if total == 0 {
		return nil, broken("a damaged cross-reference stream")
	}
	index, _ := s.dict["Index"].(array)
	if index == nil {
		index = array{raw("0"), s.dict["Size"]}
	}
	for i := 0; i+1 < len(index); i += 2 {
		first, ok1 := intOf(index[i])
		count, ok2 := intOf(index[i+1])
		if !ok1 || !ok2 {
			return nil, broken("a damaged cross-reference stream")
		}
		for n := 0; n < count && len(data) >= total; n++ {
			field := [3]int{1, 0, 0}
			at := 0
			for f, width := range w {
				if width > 0 {
					field[f] = 0
				}
				for _, b := range data[at : at+width] {
					field[f] = field[f]<<8 | int(b)
				}
				at += width
			}
			data = data[total:]
			switch field[0] {
			case 0:
				r.put(first+n, place{offset: -1})
			case 1:
				r.put(first+n, place{offset: field[1]})
			case 2:
				r.put(first+n, place{packed: true, holder: field[1], at: field[2]})
			}
		}
	}
	return s.dict, nil
}

var (
	objectHead = regexp.MustCompile(`(?:^|[\s>])(\d{1,9})\s+(\d{1,5})\s+obj\b`)
	trailerKey = []byte("trailer")
)

// search finds the objects by their headings, for a file whose index is
// missing or wrong. A later object of the same number replaces an earlier.
func (r *reader) search() {
	var packs []int
	for _, m := range objectHead.FindAllSubmatchIndex(r.src, -1) {
		num, _ := strconv.Atoi(string(r.src[m[2]:m[3]]))
		r.places[num] = place{offset: m[2]}
		packs = append(packs, num)
	}
	for at := 0; ; {
		next := bytes.Index(r.src[at:], trailerKey)
		if next < 0 {
			break
		}
		at += next + len(trailerKey)
		p := &parser{src: r.src, pos: at}
		if v, err := p.object(0); err == nil {
			if d, ok := v.(dict); ok {
				for k, item := range d {
					r.trailer[k] = item
				}
			}
		}
	}
	for _, num := range slices.Compact(packs) {
		switch v := r.fetch(num).(type) {
		case stream:
			if v.dict["Type"] == name("XRef") {
				for _, k := range []name{"Root", "Encrypt"} {
					if v.dict[k] != nil {
						r.trailer[k] = v.dict[k]
					}
				}
			}
			if v.dict["Type"] == name("ObjStm") {
				for i, inner := range r.packNumbers(v) {
					r.put(inner, place{packed: true, holder: num, at: i})
				}
			}
		case dict:
			if v["Type"] == name("Catalog") && r.trailer["Root"] == nil {
				r.trailer["Root"] = ref{num: num}
			}
		}
	}
}

// indirect reads "N G obj … endobj" at an offset.
func (r *reader) indirect(at int) (int, any, error) {
	if at < 0 || at >= len(r.src) {
		return 0, nil, broken("an object outside the file")
	}
	p := &parser{src: r.src, pos: at}
	num, ok1 := p.integer()
	_, ok2 := p.integer()
	if !ok1 || !ok2 || !p.keyword("obj") {
		return 0, nil, broken("no object where one is named")
	}
	v, err := p.object(0)
	if err != nil {
		return num, nil, err
	}
	d, ok := v.(dict)
	if !ok || !p.keyword("stream") {
		return num, v, nil
	}
	if p.pos < len(p.src) && p.src[p.pos] == '\r' {
		p.pos++
	}
	if p.pos < len(p.src) && p.src[p.pos] == '\n' {
		p.pos++
	}
	start := p.pos
	if size, ok := intOf(r.resolve(d["Length"])); ok && size >= 0 && start+size <= len(r.src) {
		p.pos = start + size
		if p.keyword("endstream") {
			return num, stream{d, r.src[start : start+size]}, nil
		}
	}
	end := bytes.Index(r.src[start:], []byte("endstream"))
	if end < 0 {
		return num, nil, broken("a stream that does not end")
	}
	data := r.src[start : start+end]
	data = bytes.TrimSuffix(data, []byte("\n"))
	return num, stream{d, bytes.TrimSuffix(data, []byte("\r"))}, nil
}

// fetch is the object of that number, or nil when it is absent or unreadable.
func (r *reader) fetch(num int) any {
	if v, done := r.read[num]; done {
		return v
	}
	at, known := r.places[num]
	if !known || r.reading[num] {
		return nil
	}
	r.reading[num] = true
	defer delete(r.reading, num)
	var v any
	if at.packed {
		if items := r.pack(at.holder); at.at < len(items) {
			v = items[at.at]
		}
	} else if found, item, err := r.indirect(at.offset); err == nil && found == num {
		v = item
	}
	r.read[num] = v
	return v
}

func (r *reader) resolve(v any) any {
	for range 32 {
		at, is := v.(ref)
		if !is {
			break
		}
		v = r.fetch(at.num)
	}
	if v == raw("null") {
		return nil
	}
	return v
}

// packHead is an object stream's bytes and its number and offset pairs.
func (r *reader) packHead(s stream) (data []byte, first int, pairs [][2]int) {
	data, err := inflated(s, r.resolve)
	first, ok1 := intOf(r.resolve(s.dict["First"]))
	count, ok2 := intOf(r.resolve(s.dict["N"]))
	if err != nil || !ok1 || !ok2 {
		return nil, 0, nil
	}
	p := &parser{src: data}
	for range count {
		num, ok1 := p.integer()
		at, ok2 := p.integer()
		if !ok1 || !ok2 {
			break
		}
		pairs = append(pairs, [2]int{num, at})
	}
	return data, first, pairs
}

func (r *reader) packNumbers(s stream) []int {
	_, _, pairs := r.packHead(s)
	out := make([]int, len(pairs))
	for i, pair := range pairs {
		out[i] = pair[0]
	}
	return out
}

func (r *reader) pack(num int) []any {
	if items, done := r.packs[num]; done {
		return items
	}
	s, ok := r.fetch(num).(stream)
	if !ok {
		return nil
	}
	data, first, pairs := r.packHead(s)
	items := make([]any, len(pairs))
	for i, pair := range pairs {
		if at := first + pair[1]; at >= 0 && at < len(data) {
			p := &parser{src: data, pos: at}
			if v, err := p.object(0); err == nil {
				items[i] = v
			}
		}
	}
	r.packs[num] = items
	return items
}

// page is one page and the number it has in its own file (0 when it is
// written inside its parent).
type page struct {
	num  int
	dict dict
}

// inherited are the entries a page takes from the tree above it.
var inherited = []name{"Resources", "MediaBox", "CropBox", "Rotate"}

// pages are the document's pages in reading order, at most limit of them.
func (r *reader) pages(limit int) []page {
	root, _ := r.resolve(r.trailer["Root"]).(dict)
	var out []page
	seen := map[int]bool{}
	var walk func(v any, above dict, depth int)
	walk = func(v any, above dict, depth int) {
		num := 0
		if at, is := v.(ref); is {
			num = at.num
			if seen[num] {
				return
			}
			seen[num] = true
		}
		node, ok := r.resolve(v).(dict)
		if !ok || depth > maxDepth || len(out) >= limit {
			return
		}
		own := make(dict, len(node)+len(inherited))
		for _, k := range inherited {
			if above[k] != nil {
				own[k] = above[k]
			}
		}
		kids, isTree := r.resolve(node["Kids"]).(array)
		if isTree {
			for _, k := range inherited {
				if node[k] != nil {
					own[k] = node[k]
				}
			}
			for _, kid := range kids {
				walk(kid, own, depth+1)
			}
			return
		}
		for k, item := range node {
			own[k] = item
		}
		out = append(out, page{num, own})
	}
	walk(root["Pages"], nil, 0)
	return out
}
