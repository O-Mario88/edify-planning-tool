package pdfdoc

import (
	"strings"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

// Latin writes text in the one-byte letters the built-in PDF fonts draw
// (WinAnsiEncoding), so that an accented name is printed whole. A letter
// those fonts do not have is drawn without its mark when it has one (ẽ as e),
// and as a question mark otherwise, so that a gap is always seen.
func Latin(text string) string {
	var b strings.Builder
	for _, r := range norm.NFC.String(text) {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
			continue
		case r == '−' || r == '‑':
			b.WriteByte('-')
			continue
		case r < 32 || r == 127:
			continue
		}
		if one, ok := charmap.Windows1252.EncodeRune(r); ok {
			b.WriteByte(one)
			continue
		}
		plain := []rune(norm.NFD.String(string(r)))[0]
		if one, ok := charmap.Windows1252.EncodeRune(plain); ok && plain != r {
			b.WriteByte(one)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}
