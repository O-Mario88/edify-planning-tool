// Package memroom keeps the gateway inside the memory of the server it runs
// on, however large a country grows and however many people read at once.
//
// A page over a whole country's work may need hundreds of megabytes while it
// is made. Fifty of them made at the same moment need more than any server
// has, and a process that asks for more than there is is stopped by the
// machine: everyone's page fails, not only the fiftieth. So:
//
//   - A request enters the room with the memory it is expected to need. When
//     the room is full it waits its turn, and small requests still pass.
//   - What a request needs is learned from the rows it read the last times.
//   - One that waited too long is told that Edify is busy (ErrBusy), before
//     anything was read or saved.
//   - Should the memory run out all the same, the largest request is stopped,
//     and told the same, so that the others and the process go on.
//
// No figure is cut short to save memory: a page is made whole or not at all.
package memroom

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"math"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// ErrBusy is given to a request there was no room for.
var ErrBusy = errors.New("memroom: no memory to spare for this request just now")

const (
	// softShare and hardShare are the percentages of the server's memory
	// where the garbage collector works harder, and where a request is
	// stopped.
	softShare = 80
	hardShare = 88
	// resting is what the process holds with nobody asking: its code, its
	// connections and its workers. The kept pages come on top.
	resting = 90 << 20
	// aRow is what a row read from the database takes while its page is made,
	// and least what any request takes. Measured over the largest pages.
	aRow  = 768
	least = 2 << 20
	// newcomer is what a kind of request never seen before is taken to need.
	newcomer = 512 << 20
	// patience is how long a reader waits for room. The website gives up on
	// an answer after 20 seconds.
	patience = 12 * time.Second
	// watching is how often the memory in use is looked at while requests are
	// being answered.
	watching = 20 * time.Millisecond
	// kinds is how many kinds of request are remembered.
	kinds = 4096
)

// Room is one process's memory.
type Room struct {
	// server is all there is, places what requests may take together.
	server, places int64
	patience       time.Duration
	using          func() (held, asked int64)
	logger         atomic.Pointer[slog.Logger]

	mu      sync.Mutex
	taken   int64
	inside  map[*work]bool
	queue   []*waiter
	learned map[string]lesson
	watched bool

	waited, refused, stopped atomic.Int64
}

// lesson is what a kind of request needed, and when that was seen. It counts
// half as much every hour that nothing as large is seen: the same page is
// light while its figures are kept and heavy when they are not, so one light
// answer says little about the next.
type lesson struct {
	need int64
	at   time.Time
}

func (l lesson) now(at time.Time) int64 {
	return int64(float64(l.need) * math.Exp2(-at.Sub(l.at).Hours()))
}

// need is what the kind what is known to need; the lock is held.
func (r *Room) need(what string) (int64, bool) {
	l, known := r.learned[what]
	return l.now(time.Now()), known
}

// work is one request in the room.
type work struct {
	room  *Room
	what  string
	place int64 // what it was let in with, or has grown to
	rows  atomic.Int64
	stop  context.CancelCauseFunc
	// alone is that no other was inside with it, asked where the process's
	// count of memory asked for stood when it began.
	alone bool
	asked int64
	left  atomic.Bool
}

type waiter struct {
	w     *work
	ready chan struct{}
}

// New is the room of a server with so much memory, in bytes; zero is not
// known, and then nobody waits.
func New(server int64) *Room {
	r := &Room{server: server, patience: patience, using: using, inside: map[*work]bool{}, learned: map[string]lesson{}}
	if server > 0 {
		r.places = max(server/100*softShare-resting-r.Kept(), server/4)
	}
	return r
}

// Process is the room of this process, read once from its container:
// EDIFY_MEMORY_LIMIT_MB says otherwise.
var Process = sync.OnceValue(func() *Room {
	server := serverMemory(os.Getenv("EDIFY_MEMORY_LIMIT_MB"), "")
	tellGo(server)
	return New(server)
})

// Log says where the room notes what it refused.
func (r *Room) Log(logger *slog.Logger) {
	r.logger.Store(logger)
	logger.Info("memory: the room for pages", slog.Int64("server_mb", r.server>>20), slog.Int64("pages_mb", r.places>>20))
}

// Kept is how much of the memory finished pages may be kept in.
func (r *Room) Kept() int64 {
	if r.server <= 0 {
		return 128 << 20
	}
	return min(1<<30, r.server/8)
}

type workKey struct{}

type patientKey struct{}

// Patiently marks work nobody is waiting for: it waits until ctx ends.
func Patiently(ctx context.Context) context.Context {
	return context.WithValue(ctx, patientKey{}, true)
}

// Rows adds rows read from the database to what the request of ctx holds.
func Rows(ctx context.Context, n int64) {
	w, _ := ctx.Value(workKey{}).(*work)
	if w == nil || n <= 0 || w.left.Load() || ctx.Value(uncountedKey{}) != nil {
		return
	}
	if need := cost(w.rows.Add(n)); need > atomic.LoadInt64(&w.place) {
		// Larger than the last times: those outside wait for it.
		w.room.mu.Lock()
		if w.room.inside[w] && need > w.place {
			w.room.taken += need - w.place
			atomic.StoreInt64(&w.place, need)
		}
		w.room.mu.Unlock()
	}
}

// Uncounted is ctx for a reading whose rows are not held: its reader counts
// what is made of them.
func Uncounted(ctx context.Context) context.Context {
	return context.WithValue(ctx, uncountedKey{}, true)
}

type uncountedKey struct{}

func cost(rows int64) int64 { return least + rows*aRow }

// Enter waits for room for one request of the kind what, and gives the
// context to answer it under and the way out. Work inside a request already
// in the room passes.
func (r *Room) Enter(ctx context.Context, what string, atLeast int64) (context.Context, func(), error) {
	if outer, _ := ctx.Value(workKey{}).(*work); r == nil || r.places == 0 || outer != nil && !outer.left.Load() {
		return ctx, func() {}, nil
	}
	w := &work{room: r, what: what}
	r.mu.Lock()
	need, known := r.need(what)
	if !known {
		need = min(newcomer, r.places/5*3)
	}
	w.place = min(max(need, atLeast, least), r.places)
	if (small(w.place, r.places) || !r.heavyWaiting()) && r.fits(w.place) {
		r.admit(w)
		r.mu.Unlock()
	} else {
		in := &waiter{w: w, ready: make(chan struct{})}
		r.queue = append(r.queue, in)
		r.mu.Unlock()
		if err := r.wait(ctx, in); err != nil {
			return ctx, nil, err
		}
	}
	inner, stop := context.WithCancelCause(ctx)
	r.mu.Lock()
	w.stop = stop
	r.mu.Unlock()
	return context.WithValue(inner, workKey{}, w), func() { r.leave(w); stop(nil) }, nil
}

func small(need, places int64) bool { return need <= places/32 }

// fits is whether so much more may be taken. An eighth is kept for small
// requests, and the first one in is never too large.
func (r *Room) fits(need int64) bool {
	room := r.places
	if !small(need, r.places) {
		room -= r.places / 8
	}
	return r.taken+need <= room || r.large() == 0
}

// large is how many requests inside are not small.
func (r *Room) large() (n int) {
	for w := range r.inside {
		if !small(w.place, r.places) {
			n++
		}
	}
	return n
}

func (r *Room) heavyWaiting() bool {
	for _, in := range r.queue {
		if !small(in.w.place, r.places) {
			return true
		}
	}
	return false
}

// admit lets w in; the lock is held.
func (r *Room) admit(w *work) {
	for other := range r.inside {
		other.alone = false
	}
	w.alone = len(r.inside) == 0
	_, w.asked = r.using()
	r.inside[w] = true
	r.taken += w.place
	if !r.watched {
		r.watched = true
		go r.watch()
	}
}

func (r *Room) wait(ctx context.Context, in *waiter) error {
	r.waited.Add(1)
	var late <-chan time.Time
	if patient, _ := ctx.Value(patientKey{}).(bool); !patient {
		timer := time.NewTimer(r.patience)
		defer timer.Stop()
		late = timer.C
	}
	var err error
	select {
	case <-in.ready:
		return nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-late:
		err = ErrBusy
	}
	r.mu.Lock()
	for i, other := range r.queue {
		if other == in {
			r.queue = append(r.queue[:i:i], r.queue[i+1:]...)
			r.next()
			r.mu.Unlock()
			if errors.Is(err, ErrBusy) {
				r.refused.Add(1)
				r.note(ctx, "memory: a request waited too long for room", in.w)
			}
			return err
		}
	}
	r.mu.Unlock()
	return nil // it was let in at the same moment
}

// next lets in those there is room for now: the large in the order they
// came, the small as they fit. The lock is held.
func (r *Room) next() {
	held := false
	left := r.queue[:0:0]
	for _, in := range r.queue {
		// What it needs may have been learned while it waited.
		if need, known := r.need(in.w.what); known {
			in.w.place = min(max(need, least), r.places)
		}
		little := small(in.w.place, r.places)
		if (little || !held) && r.fits(in.w.place) {
			r.admit(in.w)
			close(in.ready)
			continue
		}
		held = held || !little
		left = append(left, in)
	}
	r.queue = left
}

func (r *Room) leave(w *work) {
	if w.left.Swap(true) {
		return
	}
	_, asked := r.using()
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.inside, w)
	r.taken -= w.place
	needed := cost(w.rows.Load())
	if w.alone {
		// A workbook or a photograph is not made of rows. What was asked for
		// in all is some three times what was held at once.
		needed = max(needed, (asked-w.asked)/3)
	}
	before, known := r.need(w.what)
	if !known && len(r.learned) >= kinds {
		for old := range r.learned {
			delete(r.learned, old)
			break
		}
	}
	r.learned[w.what] = lesson{max(needed, before), time.Now()}
	r.next()
}

// watch stops the largest request when the memory is nearly gone, for as long
// as anyone is inside.
func (r *Room) watch() {
	tick := time.NewTicker(watching)
	defer tick.Stop()
	var stopping *work
	var since time.Time
	for range tick.C {
		r.mu.Lock()
		if len(r.inside) == 0 {
			r.watched = false
			r.mu.Unlock()
			return
		}
		held, _ := r.using()
		if held < r.server/100*hardShare || r.inside[stopping] && time.Since(since) < time.Second {
			r.mu.Unlock()
			continue
		}
		var largest *work
		for w := range r.inside {
			if w != stopping && w.stop != nil && !small(w.place, r.places) && (largest == nil || w.place > largest.place) {
				largest = w
			}
		}
		if largest != nil {
			stopping, since = largest, time.Now()
			// It leaves larger than it was thought to be.
			known, _ := r.need(largest.what)
			r.learned[largest.what] = lesson{min(r.places, max(known, largest.place)/2*3), time.Now()}
			largest.stop(ErrBusy)
		}
		r.mu.Unlock()
		if largest != nil {
			r.stopped.Add(1)
			r.note(context.Background(), "memory: the largest request was stopped so that the rest go on", largest)
		}
	}
}

// Stopped is whether the request of ctx was stopped for its size, so that
// what it answers is not its own answer.
func Stopped(ctx context.Context) bool { return errors.Is(context.Cause(ctx), ErrBusy) }

func (r *Room) note(ctx context.Context, words string, w *work) {
	if logger := r.logger.Load(); logger != nil {
		held, _ := r.using()
		logger.WarnContext(ctx, words, slog.String("what", w.what), slog.Int64("needs_mb", atomic.LoadInt64(&w.place)>>20),
			slog.Int64("held_mb", held>>20), slog.Int64("server_mb", r.server>>20))
	}
}

// Report is the room as it stands.
type Report struct {
	Server, Places, Taken, Held int64
	Inside, Waiting             int
	Waited, Refused, Stopped    int64
	// Largest are the requests that need the most memory, and how much.
	Largest []Need
}

// Need is a kind of request and what it was last seen to need.
type Need struct {
	What  string
	Bytes int64
}

// Report is how full the room is, and what it did since the start.
func (r *Room) Report() Report {
	held, _ := r.using()
	r.mu.Lock()
	defer r.mu.Unlock()
	needs := make([]Need, 0, len(r.learned))
	for what, l := range r.learned {
		needs = append(needs, Need{what, l.now(time.Now())})
	}
	slices.SortFunc(needs, func(a, b Need) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.What, b.What))
	})
	return Report{Largest: needs[:min(len(needs), 10)], Server: r.server, Places: r.places, Taken: r.taken, Held: held, Inside: len(r.inside), Waiting: len(r.queue),
		Waited: r.waited.Load(), Refused: r.refused.Load(), Stopped: r.stopped.Load()}
}
