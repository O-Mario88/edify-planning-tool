package readcache

import "reflect"

// weigh is how much memory a value takes, everything it points to among it.
// It is measured, not guessed: a page of thousands of rows takes ten times
// its size on the wire, and one counted too small pushes the process over its
// server's memory while the limit here still looks far away.
func weigh(value any) int64 {
	if set, ok := value.(*rowset); ok {
		return set.bytes
	}
	w := weighing{seen: map[uintptr]bool{}}
	v := reflect.ValueOf(value)
	if !v.IsValid() {
		return 0
	}
	w.add(int64(v.Type().Size()))
	w.behind(v)
	return w.sum
}

type weighing struct {
	seen map[uintptr]bool
	sum  int64
}

func (w *weighing) add(n int64) { w.sum += n }

// piece is a piece of memory of its own: they come in rounded sizes.
func (w *weighing) piece(n int64) {
	if n > 0 {
		w.add(max(16, n+n/8))
	}
}

// behind adds what v points to; v's own words are counted already.
func (w *weighing) behind(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() || w.met(v.Pointer()) {
			return
		}
		w.piece(int64(v.Type().Elem().Size()))
		w.behind(v.Elem())
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		inner := v.Elem()
		if inner.Kind() != reflect.Pointer {
			w.piece(int64(inner.Type().Size()))
		}
		w.behind(inner)
	case reflect.String:
		w.piece(int64(v.Len()))
	case reflect.Slice:
		if v.IsNil() || v.Cap() == 0 || w.met(v.Pointer()) {
			return
		}
		w.piece(int64(v.Cap()) * int64(v.Type().Elem().Size()))
		if pointed(v.Type().Elem()) {
			for i := range v.Len() {
				w.behind(v.Index(i))
			}
		}
	case reflect.Array:
		if pointed(v.Type().Elem()) {
			for i := range v.Len() {
				w.behind(v.Index(i))
			}
		}
	case reflect.Map:
		if v.IsNil() || w.met(v.Pointer()) {
			return
		}
		each := int64(v.Type().Key().Size() + v.Type().Elem().Size())
		w.piece(48 + int64(v.Len())*each*2)
		for at := v.MapRange(); at.Next(); {
			w.behind(at.Key())
			w.behind(at.Value())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			// A message's own bookkeeping points to its type's description,
			// which all of them share.
			if f := v.Type().Field(i); f.Type.PkgPath() != "google.golang.org/protobuf/internal/impl" {
				w.behind(v.Field(i))
			}
		}
	default:
		// Numbers, functions and channels hold nothing more.
	}
}

func (w *weighing) met(at uintptr) bool {
	if w.seen[at] {
		return true
	}
	w.seen[at] = true
	return false
}

func pointed(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.String, reflect.Slice, reflect.Map, reflect.Array, reflect.Struct:
		return true
	default:
		return false
	}
}
