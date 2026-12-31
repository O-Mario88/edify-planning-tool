// Package rowtext reads the text of many database rows and holds each
// different word once. A country's year of work names the same few schools,
// people and states hundreds of thousands of times; a copy for every row is
// most of what such a reading takes in memory.
package rowtext

// Words are the words of one reading. Not for use by several goroutines.
type Words struct{ seen map[string]string }

// New is an empty set of words.
func New() *Words { return &Words{seen: map[string]string{}} }

// Into are scan targets that put a column's text in each of the fields. A
// database null becomes an empty text.
func (w *Words) Into(fields ...*string) []any {
	out := make([]any, len(fields))
	for i, field := range fields {
		out[i] = &target{words: w, field: field}
	}
	return out
}

type target struct {
	words *Words
	field *string
}

// ScanBytes is pgtype.BytesScanner: raw is the driver's own and is copied
// only the first time a word is met.
func (t *target) ScanBytes(raw []byte) error {
	word, met := t.words.seen[string(raw)]
	if !met {
		word = string(raw)
		t.words.seen[word] = word
	}
	*t.field = word
	return nil
}
