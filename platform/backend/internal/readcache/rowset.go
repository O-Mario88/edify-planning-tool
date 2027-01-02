package readcache

import (
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// rowset is a query's whole answer, as PostgreSQL sent it. It is shared by
// all who read it and never changed.
type rowset struct {
	fields []pgconn.FieldDescription
	// cells are the rows' values one after the other; nil is NULL.
	cells [][]byte
	bytes int64
}

func (s *rowset) rows() int {
	if len(s.fields) == 0 {
		return 0
	}
	return len(s.cells) / len(s.fields)
}

var errTooBig = errors.New("readcache: an answer is too big to keep")

// arena holds many short values in few pieces of memory: a piece of its own
// for each would take more than the values do.
type arena struct {
	free []byte
	took int64
}

func (a *arena) keep(value []byte) []byte {
	if value == nil {
		return nil // NULL
	}
	if len(value) == 0 {
		return []byte{} // an empty text, which is not NULL
	}
	if len(value) > len(a.free) {
		size := max(len(value), min(64<<10, max(512, int(a.took))))
		a.free = make([]byte, size)
		a.took += int64(size)
	}
	own := a.free[:len(value):len(value)]
	a.free = a.free[len(value):]
	copy(own, value)
	return own
}

// gather reads rows to their end. An answer over the limit is let go of at
// once, however long it is: a whole country's work is read by the page row by
// row, and a second copy of it here would be larger than the page.
func gather(rows pgx.Rows, limit int64) (*rowset, error) {
	defer rows.Close()
	set, own := &rowset{}, arena{}
	for rows.Next() {
		if set.fields == nil {
			// While the connection is still this query's: it describes the
			// next one's columns in the same place, and after the last row
			// somebody else may already have it.
			set.fields = slices.Clone(rows.FieldDescriptions())
		}
		for _, cell := range rows.RawValues() {
			// The connection uses its buffer again for the next row.
			set.cells = append(set.cells, own.keep(cell))
			set.bytes += int64(len(cell)) + cellBytes
		}
		if set.bytes > limit {
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
			return nil, errTooBig
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return set, nil
}

// cellBytes is what holding a value takes beside its own bytes.
const cellBytes = 32

const rowsetVersion = 1

// pack writes the answer as bytes, for Redis and the database.
func (s *rowset) pack() []byte {
	out := make([]byte, 0, s.bytes+64*int64(len(s.fields))+16)
	out = append(out, rowsetVersion)
	out = binary.AppendUvarint(out, uint64(len(s.fields)))
	for _, f := range s.fields {
		out = binary.AppendUvarint(out, uint64(len(f.Name)))
		out = append(out, f.Name...)
		out = binary.AppendUvarint(out, uint64(f.DataTypeOID))
		out = binary.AppendUvarint(out, uint64(f.Format)) //nolint:gosec // 0 or 1
		out = binary.AppendVarint(out, int64(f.TypeModifier))
	}
	out = binary.AppendUvarint(out, uint64(len(s.cells)))
	for _, cell := range s.cells {
		if cell == nil {
			out = append(out, 0)
			continue
		}
		out = binary.AppendUvarint(out, uint64(len(cell))+1)
		out = append(out, cell...)
	}
	return out
}

func unpack(raw []byte) (*rowset, error) {
	at, broken := 0, false
	number := func() uint64 {
		n, size := binary.Uvarint(raw[min(at, len(raw)):])
		if size <= 0 {
			broken = true
			return 0
		}
		at += size
		return n
	}
	take := func(n uint64) []byte {
		if broken || n > uint64(len(raw)-at) {
			broken = true
			return nil
		}
		part := raw[at : at+int(n) : at+int(n)] //nolint:gosec // bounded just above
		at += int(n)                            //nolint:gosec // as above
		return part
	}
	if len(raw) == 0 || raw[0] != rowsetVersion {
		return nil, errors.New("readcache: a summary is in another form")
	}
	at = 1
	set := &rowset{}
	for n := number(); n > 0 && !broken; n-- {
		f := pgconn.FieldDescription{Name: string(take(number()))}
		f.DataTypeOID = uint32(number()) //nolint:gosec // written from one
		f.Format = int16(number())       //nolint:gosec // as above
		modifier, size := binary.Varint(raw[min(at, len(raw)):])
		if size <= 0 {
			broken = true
			break
		}
		at += size
		f.TypeModifier = int32(modifier) //nolint:gosec // as above
		set.fields = append(set.fields, f)
	}
	n := number()
	if broken || n > uint64(len(raw)) || len(set.fields) > 0 && n%uint64(len(set.fields)) != 0 {
		return nil, errors.New("readcache: a summary is cut short")
	}
	set.cells = make([][]byte, 0, n)
	for ; n > 0 && !broken; n-- {
		size := number()
		if size == 0 {
			set.cells = append(set.cells, nil)
			continue
		}
		cell := take(size - 1)
		if cell == nil {
			cell = []byte{}
		}
		set.cells = append(set.cells, cell)
	}
	set.bytes = int64(len(raw)) + cellBytes*int64(len(set.cells))
	if broken || at != len(raw) {
		return nil, errors.New("readcache: a summary is cut short")
	}
	return set, nil
}

// maps are type maps for reading kept answers: one is not for use by two at
// the same time.
var maps = sync.Pool{New: func() any { return pgtype.NewMap() }}

// replay reads a kept answer as if it had just been sent. It scans the way
// pgx's own rows do.
type replay struct {
	set   *rowset
	next  int
	row   [][]byte
	types *pgtype.Map
	plans []pgtype.ScanPlan
	into  []reflect.Type
	err   error
	over  bool
}

func newReplay(set *rowset) *replay {
	return &replay{set: set, types: maps.Get().(*pgtype.Map)} //nolint:forcetypeassert // New gives nothing else
}

func (r *replay) Close() {
	if r.over {
		return
	}
	r.over = true
	maps.Put(r.types)
	r.types = nil
}

func (r *replay) Err() error                                   { return r.err }
func (r *replay) Conn() *pgx.Conn                              { return nil }
func (r *replay) FieldDescriptions() []pgconn.FieldDescription { return r.set.fields }
func (r *replay) RawValues() [][]byte                          { return r.row }
func (r *replay) TypeMap() *pgtype.Map                         { return r.types }

func (r *replay) CommandTag() pgconn.CommandTag {
	return pgconn.NewCommandTag(fmt.Sprintf("SELECT %d", r.set.rows()))
}

func (r *replay) Next() bool {
	if r.over || r.err != nil {
		return false
	}
	if r.next >= r.set.rows() {
		r.Close()
		return false
	}
	width := len(r.set.fields)
	r.row = r.set.cells[r.next*width : (r.next+1)*width]
	r.next++
	return true
}

func (r *replay) fail(err error) error {
	if r.err == nil {
		r.err = err
	}
	r.Close()
	return err
}

func (r *replay) Scan(dest ...any) error {
	if r.over || r.row == nil {
		return errors.New("readcache: no row to read")
	}
	if len(dest) == 1 {
		if own, ok := dest[0].(pgx.RowScanner); ok {
			if err := own.ScanRow(r); err != nil {
				return r.fail(err)
			}
			return nil
		}
	}
	if len(dest) != len(r.set.fields) {
		return r.fail(fmt.Errorf("number of field descriptions must equal number of destinations, got %d and %d", len(r.set.fields), len(dest)))
	}
	if r.plans == nil {
		r.plans, r.into = make([]pgtype.ScanPlan, len(dest)), make([]reflect.Type, len(dest))
	}
	for i, dst := range dest {
		if dst == nil {
			continue
		}
		if kind := reflect.TypeOf(dst); r.into[i] != kind {
			r.plans[i], r.into[i] = r.types.PlanScan(r.set.fields[i].DataTypeOID, r.set.fields[i].Format, dst), kind
		}
		if err := r.plans[i].Scan(r.row[i], dst); err != nil {
			return r.fail(pgx.ScanArgError{ColumnIndex: i, FieldName: r.set.fields[i].Name, Err: err})
		}
	}
	return nil
}

func (r *replay) Values() ([]any, error) {
	if r.over || r.row == nil {
		return nil, errors.New("rows is closed")
	}
	out := make([]any, len(r.row))
	for i, cell := range r.row {
		field := r.set.fields[i]
		kind, known := r.types.TypeForOID(field.DataTypeOID)
		switch {
		case cell == nil:
		case known:
			value, err := kind.Codec.DecodeValue(r.types, field.DataTypeOID, field.Format, cell)
			if err != nil {
				return nil, r.fail(err)
			}
			out[i] = value
		case field.Format == pgx.TextFormatCode:
			out[i] = string(cell)
		default:
			out[i] = slices.Clone(cell)
		}
	}
	return out, nil
}

// oneRow is a kept answer read as QueryRow's.
type oneRow struct{ rows pgx.Rows }

func (r oneRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return pgx.ErrNoRows
	}
	return r.rows.Scan(dest...)
}

type failedRow struct{ err error }

func (r failedRow) Scan(...any) error { return r.err }

var _ pgx.Rows = (*replay)(nil)
