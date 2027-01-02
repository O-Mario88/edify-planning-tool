package countryhost

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

const (
	stopWait     = 20 * time.Second
	firstBackoff = time.Second
	mostBackoff  = time.Minute
	// One that ran this long before it stopped is started again at once.
	steady = 5 * time.Minute
)

// program is one process of one country's copy.
type program struct {
	name string
	path string
	args []string
	dir  string
	env  []string
}

// keep runs p until ctx ends, starting it again whenever it stops.
func (p program) keep(ctx context.Context, logger *slog.Logger, out io.Writer) {
	// The kernel ties "stop with your parent" to the thread that started
	// the program, so that thread is held.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	backoff := firstBackoff
	for ctx.Err() == nil {
		began := time.Now()
		cmd := exec.Command(p.path, p.args...) //nolint:gosec // the installed build's own programs
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr, cmd.SysProcAttr = p.dir, p.env, out, out, attributes()
		if err := cmd.Start(); err != nil {
			logger.Error("a program could not be started", slog.String("program", p.name), slog.String("error", err.Error()))
		} else {
			ended := make(chan struct{})
			go func(pid int) {
				select {
				case <-ended:
				case <-ctx.Done():
					_ = syscall.Kill(-pid, syscall.SIGTERM)
					select {
					case <-ended:
					case <-time.After(stopWait):
						_ = syscall.Kill(-pid, syscall.SIGKILL)
					}
				}
			}(cmd.Process.Pid)
			err := cmd.Wait()
			close(ended)
			if ctx.Err() != nil {
				return
			}
			logger.Error("a program stopped and will be started again", slog.String("program", p.name), slog.Any("error", err))
		}
		if time.Since(began) > steady {
			backoff = firstBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, mostBackoff)
	}
}

// answers waits for url to answer 200.
func answers(ctx context.Context, url string, within time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return false
		}
		if res, err := client.Do(req); err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(300 * time.Millisecond):
		}
	}
}
