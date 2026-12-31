package memroom

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const mb = 1 << 20

// room is a server of 1,000 MB for pages whose own use is what the test says.
func room(held *atomic.Int64) *Room {
	r := New(1 << 30)
	r.places, r.patience = 1000*mb, 100*time.Millisecond
	r.using = func() (int64, int64) { return held.Load(), 0 }
	return r
}

func (r *Room) knows(what string, need int64) { r.learned[what] = lesson{need, time.Now()} }

func enter(t *testing.T, r *Room, what string) (context.Context, func()) {
	t.Helper()
	ctx, leave, err := r.Enter(t.Context(), what, 0)
	if err != nil {
		t.Fatalf("%s was refused: %v", what, err)
	}
	return ctx, leave
}

func TestLargePagesTakeTurnsAndSmallOnesPass(t *testing.T) {
	r := room(&atomic.Int64{})
	r.knows("country", 600*mb)
	r.knows("save", 4*mb)
	_, leave := enter(t, r, "country")

	// A second large page does not fit: told to try again after its patience.
	if _, _, err := r.Enter(t.Context(), "country", 0); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second country page: %v, want ErrBusy", err)
	}
	// Small requests pass while large ones wait.
	r.patience = 5 * time.Second
	in := make(chan func())
	go func() {
		_, leave, err := r.Enter(t.Context(), "country", 0)
		if err != nil {
			t.Error(err)
		}
		in <- leave
	}()
	for r.Report().Waiting == 0 {
		time.Sleep(time.Millisecond)
	}
	_, done := enter(t, r, "save")
	done()
	select {
	case <-in:
		t.Fatal("the second large page was let in beside the first")
	default:
	}
	leave()
	(<-in)()
	if n := r.Report(); n.Taken != 0 || n.Inside != 0 || n.Waiting != 0 || n.Refused != 1 {
		t.Errorf("the room is not empty after everyone left: %+v", n)
	}
}

func TestAPageLargerThanTheRoomIsMadeAlone(t *testing.T) {
	r := room(&atomic.Int64{})
	r.knows("huge", 5000*mb)
	_, leave := enter(t, r, "huge")
	leave()
}

func TestWhatAPageNeedsIsLearnedFromItsRows(t *testing.T) {
	r := room(&atomic.Int64{})
	ctx, leave := enter(t, r, "page")
	Rows(ctx, 1000)
	Rows(Uncounted(ctx), 1<<40)
	leave()
	if got, want := r.learned["page"].need, cost(1000); got != want {
		t.Errorf("after 1,000 rows the page is taken to need %d, want %d", got, want)
	}
	// A larger one grows while it is inside, and leaves nothing behind.
	ctx, leave = enter(t, r, "page")
	Rows(ctx, 100_000)
	if got, want := r.Report().Taken, cost(100_000); got != want {
		t.Errorf("a growing page holds %d, want %d", got, want)
	}
	leave()
	Rows(ctx, 5)
	if got := r.Report().Taken; got != 0 {
		t.Errorf("%d is still taken by a page that left", got)
	}
}

func TestALightAnswerDoesNotMakeAHeavyPageLight(t *testing.T) {
	r := room(&atomic.Int64{})
	r.knows("page", 400*mb)
	for range 50 {
		_, leave := enter(t, r, "page")
		leave()
	}
	if got := r.learned["page"].now(time.Now()); got < 399*mb {
		t.Errorf("after fifty light answers a heavy page is taken to need %d MB", got/mb)
	}
	if got := r.learned["page"].now(time.Now().Add(2 * time.Hour)); got < 99*mb || got > 101*mb {
		t.Errorf("two hours later it is taken to need %d MB, want 100", got/mb)
	}
}

func TestWorkInsideARequestIsNotCountedTwice(t *testing.T) {
	r := room(&atomic.Int64{})
	r.knows("page", 900*mb)
	ctx, leave := enter(t, r, "page")
	if _, inner, err := r.Enter(ctx, "page", 0); err != nil {
		t.Fatalf("a part of the page waited for its own page: %v", err)
	} else {
		inner()
	}
	leave()
	if got := r.Report().Taken; got != 0 {
		t.Errorf("%d is still taken", got)
	}
}

func TestTheLargestIsStoppedWhenMemoryIsNearlyGone(t *testing.T) {
	var held atomic.Int64
	r := room(&held)
	r.knows("country", 500*mb)
	r.knows("team", 200*mb)
	large, leaveLarge := enter(t, r, "country")
	other, leaveOther := enter(t, r, "team")
	held.Store(1 << 30)
	select {
	case <-large.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was stopped at the server's limit")
	}
	held.Store(0)
	if !Stopped(large) || other.Err() != nil {
		t.Errorf("stopped: the large %v, the other %v; want only the large", Stopped(large), other.Err())
	}
	leaveLarge()
	leaveOther()
	if r.learned["country"].need <= 500*mb {
		t.Error("the page that was stopped is not taken to need more the next time")
	}
}

func TestManyAtOnceNeverTakeMoreThanThereIs(t *testing.T) {
	r := room(&atomic.Int64{})
	r.patience = time.Minute
	r.knows("page", 300*mb)
	var inside, most atomic.Int64
	var all sync.WaitGroup
	for range 60 {
		all.Go(func() {
			_, leave, err := r.Enter(t.Context(), "page", 0)
			if err != nil {
				t.Error(err)
				return
			}
			n := inside.Add(1)
			for was := most.Load(); n > was && !most.CompareAndSwap(was, n); was = most.Load() {
			}
			time.Sleep(time.Millisecond)
			inside.Add(-1)
			leave()
		})
	}
	all.Wait()
	if most.Load() > 2 {
		t.Errorf("%d pages of 300 MB were made at once in 1,000 MB with an eighth kept free", most.Load())
	}
}

func TestTheServersMemoryIsReadFromItsContainer(t *testing.T) {
	for name, c := range map[string]struct {
		setting string
		files   map[string]string
		want    int64
	}{
		"a container":             {files: map[string]string{"sys/fs/cgroup/memory.max": "1073741824\n", "proc/meminfo": "MemTotal:       16777216 kB\n"}, want: 1 << 30},
		"an older container":      {files: map[string]string{"sys/fs/cgroup/memory/memory.limit_in_bytes": "536870912\n"}, want: 512 * mb},
		"no limit but the server": {files: map[string]string{"sys/fs/cgroup/memory.max": "max\n", "proc/meminfo": "MemFree: 1 kB\nMemTotal:  2097152 kB\n"}, want: 2 << 30},
		"said by hand":            {setting: "768", files: map[string]string{"sys/fs/cgroup/memory.max": "1073741824\n"}, want: 768 * mb},
		"not known":               {want: 0},
	} {
		dir := t.TempDir()
		for file, text := range c.files {
			path := filepath.Join(dir, file)
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := serverMemory(c.setting, dir); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	if _, leave, err := New(0).Enter(t.Context(), "page", 0); err != nil {
		t.Errorf("a server whose memory is not known refuses: %v", err)
	} else {
		leave()
	}
}

func TestADownloadThereIsNoRoomForIsAskedToComeBack(t *testing.T) {
	r := room(&atomic.Int64{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /file", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r.knows("GET /file", 900*mb)
	_, leave := enter(t, r, "GET /file")
	get := func(path string) *httptest.ResponseRecorder {
		out := httptest.NewRecorder()
		r.HTTP(mux).ServeHTTP(out, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		return out
	}
	if out := get("/file"); out.Code != http.StatusServiceUnavailable || out.Header().Get("Retry-After") == "" {
		t.Errorf("with the room full a download answers %d", out.Code)
	}
	if out := get("/healthz"); out.Code != http.StatusNoContent {
		t.Errorf("with the room full the health check answers %d", out.Code)
	}
	leave()
	if out := get("/file"); out.Code != http.StatusNoContent {
		t.Errorf("with room again the download answers %d", out.Code)
	}
}
