package formpdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"strconv"
)

// The PDF object types. Numbers, strings and literals are kept as the bytes
// the file wrote (raw), because joining pages never needs their value beyond
// an integer; what holds references is parsed.
type (
	raw   string
	name  string
	array []any
	dict  map[name]any
	ref   struct{ num, gen int }
	// stream is a dictionary and its bytes, still encoded.
	stream struct {
		dict dict
		data []byte
	}
)

// maxDepth stops a file nested to exhaust the stack.
const maxDepth = 200

// maxInflated is the most one internal stream may decompress to.
const maxInflated = 64 << 20

type parser struct {
	src []byte
	pos int
}

func broken(format string, args ...any) error {
	return fmt.Errorf("formpdf: "+format, args...)
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func isDelimiter(c byte) bool { return bytes.IndexByte([]byte("()<>[]{}/%"), c) >= 0 }

func (p *parser) skip() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch {
		case isSpace(c):
			p.pos++
		case c == '%':
			for p.pos < len(p.src) && p.src[p.pos] != '\n' && p.src[p.pos] != '\r' {
				p.pos++
			}
		default:
			return
		}
	}
}

// word reads a run of regular characters.
func (p *parser) word() string {
	start := p.pos
	for p.pos < len(p.src) && !isSpace(p.src[p.pos]) && !isDelimiter(p.src[p.pos]) {
		p.pos++
	}
	return string(p.src[start:p.pos])
}

func (p *parser) integer() (int, bool) {
	p.skip()
	at := p.pos
	n, err := strconv.Atoi(p.word())
	if err != nil {
		p.pos = at
		return 0, false
	}
	return n, true
}

func (p *parser) keyword(want string) bool {
	p.skip()
	if bytes.HasPrefix(p.src[p.pos:], []byte(want)) {
		p.pos += len(want)
		return true
	}
	return false
}

func (p *parser) object(depth int) (any, error) {
	if depth > maxDepth {
		return nil, broken("nested too deeply")
	}
	p.skip()
	if p.pos >= len(p.src) {
		return nil, broken("the file ends inside an object")
	}
	switch c := p.src[p.pos]; {
	case c == '/':
		p.pos++
		return name(p.word()), nil
	case c == '(':
		return p.literal()
	case c == '<' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '<':
		p.pos += 2
		return p.dictionary(depth)
	case c == '<':
		end := bytes.IndexByte(p.src[p.pos:], '>')
		if end < 0 {
			return nil, broken("an unclosed string")
		}
		out := raw(p.src[p.pos : p.pos+end+1])
		p.pos += end + 1
		return out, nil
	case c == '[':
		p.pos++
		out := array{}
		for {
			p.skip()
			if p.pos < len(p.src) && p.src[p.pos] == ']' {
				p.pos++
				return out, nil
			}
			item, err := p.object(depth + 1)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
	case isDelimiter(c):
		return nil, broken("an unexpected %q", c)
	}
	if num, ok := p.integer(); ok {
		after := p.pos
		if gen, ok := p.integer(); ok && num >= 0 && gen >= 0 {
			p.skip()
			if p.pos < len(p.src) && p.src[p.pos] == 'R' &&
				(p.pos+1 == len(p.src) || isSpace(p.src[p.pos+1]) || isDelimiter(p.src[p.pos+1])) {
				p.pos++
				return ref{num, gen}, nil
			}
		}
		p.pos = after
		return raw(strconv.Itoa(num)), nil
	}
	return raw(p.word()), nil
}

func (p *parser) literal() (any, error) {
	start, depth := p.pos, 0
	for ; p.pos < len(p.src); p.pos++ {
		switch p.src[p.pos] {
		case '\\':
			p.pos++
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				p.pos++
				return raw(p.src[start:p.pos]), nil
			}
		}
	}
	return nil, broken("an unclosed string")
}

func (p *parser) dictionary(depth int) (any, error) {
	out := dict{}
	for {
		p.skip()
		if bytes.HasPrefix(p.src[p.pos:], []byte(">>")) {
			p.pos += 2
			return out, nil
		}
		key, err := p.object(depth + 1)
		if err != nil {
			return nil, err
		}
		k, ok := key.(name)
		if !ok {
			return nil, broken("a dictionary key that is not a name")
		}
		if out[k], err = p.object(depth + 1); err != nil {
			return nil, err
		}
	}
}

func intOf(v any) (int, bool) {
	r, ok := v.(raw)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(string(r))
	return n, err == nil
}

// write writes v as PDF source; at renames each reference.
func write(b *bytes.Buffer, v any, at func(ref) string) {
	switch v := v.(type) {
	case raw:
		b.WriteString(string(v))
	case name:
		b.WriteString("/" + string(v))
	case ref:
		b.WriteString(at(v))
	case array:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(' ')
			}
			write(b, item, at)
		}
		b.WriteByte(']')
	case dict:
		b.WriteString("<<")
		for _, k := range sortedKeys(v) {
			b.WriteString("/" + string(k) + " ")
			write(b, v[k], at)
			b.WriteByte('\n')
		}
		b.WriteString(">>")
	case stream:
		d := make(dict, len(v.dict)+1)
		for k, item := range v.dict {
			d[k] = item
		}
		d["Length"] = raw(strconv.Itoa(len(v.data)))
		write(b, d, at)
		b.WriteString("\nstream\n")
		b.Write(v.data)
		b.WriteString("\nendstream")
	default:
		b.WriteString("null")
	}
}

// inflated is a cross-reference or object stream's own bytes: Flate or no
// filter, with the predictors those streams use.
func inflated(s stream, resolve func(any) any) ([]byte, error) {
	filter, params := resolve(s.dict["Filter"]), resolve(s.dict["DecodeParms"])
	if list, ok := filter.(array); ok {
		if len(list) > 1 {
			return nil, broken("an internal stream with several filters")
		}
		filter = nil
		if len(list) == 1 {
			filter = resolve(list[0])
		}
	}
	if list, ok := params.(array); ok {
		params = nil
		if len(list) == 1 {
			params = resolve(list[0])
		}
	}
	if filter == nil {
		return s.data, nil
	}
	if filter != name("FlateDecode") && filter != name("Fl") {
		return nil, broken("an internal stream encoded with %v", filter)
	}
	z, err := zlib.NewReader(bytes.NewReader(s.data))
	if err != nil {
		return nil, broken("an internal stream: %w", err)
	}
	out, err := io.ReadAll(io.LimitReader(z, maxInflated+1))
	if len(out) > maxInflated {
		return nil, broken("an internal stream too large")
	}
	// A stream whose checksum is damaged but whose bytes came out is read.
	if err != nil && len(out) == 0 {
		return nil, broken("an internal stream: %w", err)
	}
	p, _ := params.(dict)
	number := func(key name, fallback int) int {
		if n, ok := intOf(resolve(p[key])); ok {
			return n
		}
		return fallback
	}
	predictor := number("Predictor", 1)
	if predictor < 2 {
		return out, nil
	}
	if predictor < 10 {
		return nil, broken("an internal stream with predictor %d", predictor)
	}
	return unpredicted(out, number("Colors", 1), number("BitsPerComponent", 8), number("Columns", 1))
}

// unpredicted undoes PNG's row filters.
func unpredicted(in []byte, colors, bits, columns int) ([]byte, error) {
	if colors < 1 || colors > 32 || bits < 1 || bits > 16 || columns < 1 || columns > 1<<20 {
		return nil, broken("an internal stream with impossible columns")
	}
	wide, step := (colors*bits*columns+7)/8, (colors*bits+7)/8
	before := make([]byte, wide)
	var out []byte
	for len(in) > 1 {
		kind := in[0]
		row := append([]byte(nil), in[1:min(len(in), wide+1)]...)
		in = in[min(len(in), wide+1):]
		row = append(row, make([]byte, wide-len(row))...)
		for i := range row {
			var left, corner byte
			if i >= step {
				left, corner = row[i-step], before[i-step]
			}
			switch kind {
			case 0:
			case 1:
				row[i] += left
			case 2:
				row[i] += before[i]
			case 3:
				row[i] += byte((int(left) + int(before[i])) / 2)
			case 4:
				row[i] += paeth(left, before[i], corner)
			default:
				return nil, broken("an internal stream with row filter %d", kind)
			}
		}
		out, before = append(out, row...), row
	}
	return out, nil
}

func paeth(a, b, c byte) byte {
	abs := func(n int) int { return max(n, -n) }
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	default:
		return c
	}
}
