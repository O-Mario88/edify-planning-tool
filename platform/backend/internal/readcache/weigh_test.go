package readcache

import (
	"errors"
	"math"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// What is kept is counted at its true size: a page counted at a fraction of
// it filled the server's memory while the limit looked far away.
func TestWhatIsKeptIsWeighedAsItIs(t *testing.T) {
	page := func() any {
		rows := &screensv1.PageDataRows{}
		for i := range 40_000 {
			rows.Rows = append(rows.Rows, &screensv1.PageDataRow{Label: strings.Repeat("a", i%30), Value: strings.Repeat("b", i%9)})
		}
		return rows
	}
	figures := func() any {
		out := map[string][]*string{}
		for i := range 20_000 {
			word := strings.Repeat("c", 1+i%50)
			out[word] = append(out[word], &word)
		}
		return out
	}
	for name, build := range map[string]func() any{"a page": page, "figures": figures} {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		value := build()
		runtime.GC()
		runtime.ReadMemStats(&after)
		took := float64(after.HeapAlloc) - float64(before.HeapAlloc)
		if ratio := float64(weigh(value)) / took; ratio < 0.7 || ratio > 1.5 {
			t.Errorf("%s of %.0f bytes is weighed as %d", name, took, weigh(value))
		}
		runtime.KeepAlive(value)
	}
}

// answer is a query's rows as the driver hands them over, in one buffer.
type answer struct {
	pgx.Rows
	left   [][]*string
	row    [][]byte
	buffer []byte
	closed bool
}

func (a *answer) Next() bool {
	if a.closed || len(a.left) == 0 {
		return false
	}
	a.row, a.buffer = nil, a.buffer[:0]
	for _, cell := range a.left[0] {
		if cell == nil {
			a.row = append(a.row, nil)
			continue
		}
		at := len(a.buffer)
		a.buffer = append(a.buffer, *cell...)
		a.row = append(a.row, a.buffer[at:len(a.buffer):len(a.buffer)])
	}
	a.left = a.left[1:]
	return true
}
func (a *answer) RawValues() [][]byte { return a.row }
func (a *answer) Err() error          { return nil }
func (a *answer) Close()              { a.closed = true }
func (a *answer) FieldDescriptions() []pgconn.FieldDescription {
	return []pgconn.FieldDescription{{Name: "a", DataTypeOID: pgtype.TextOID}, {Name: "b", DataTypeOID: pgtype.TextOID}}
}

func TestAnEmptyTextIsNotANull(t *testing.T) {
	empty, word := "", "Gulu"
	rows := &answer{buffer: make([]byte, 0, 64), left: [][]*string{{&empty, nil}, {&word, &empty}, {nil, &word}}}
	set, err := gather(rows, math.MaxInt64)
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []*rowset{set, mustUnpack(t, set.pack())} {
		var got []string
		for r := newReplay(kept); r.Next(); {
			for i := range 2 {
				var cell *string
				dest := []any{nil, nil}
				dest[i] = &cell
				if err := r.Scan(dest...); err != nil {
					t.Fatal(err)
				}
				if cell == nil {
					got = append(got, "null")
				} else {
					got = append(got, "'"+*cell+"'")
				}
			}
		}
		if text := strings.Join(got, " "); text != "'' null 'Gulu' '' null 'Gulu'" {
			t.Errorf("read back %s", text)
		}
	}
}

func mustUnpack(t *testing.T, raw []byte) *rowset {
	t.Helper()
	set, err := unpack(raw)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func TestAnAnswerTooBigIsLetGoOf(t *testing.T) {
	word := strings.Repeat("x", 100)
	rows := &answer{buffer: make([]byte, 0, 512)}
	for range 1000 {
		rows.left = append(rows.left, []*string{&word, &word})
	}
	set, err := gather(rows, 10_000)
	if set != nil || !errors.Is(err, errTooBig) || !rows.closed || len(rows.left) < 900 {
		t.Errorf("an answer past the limit: set %v, error %v, closed %v, %d rows left", set != nil, err, rows.closed, len(rows.left))
	}
}
