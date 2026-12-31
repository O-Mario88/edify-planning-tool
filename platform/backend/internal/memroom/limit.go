package memroom

import (
	"math"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
)

// serverMemory is how much memory this process may use in all: what the
// container it runs in is given, or the machine has. mounted is "" outside
// tests. Zero is not known.
func serverMemory(setting, mounted string) int64 {
	if mb, err := strconv.ParseInt(strings.TrimSpace(setting), 10, 64); err == nil && mb > 0 {
		return mb << 20
	}
	least := int64(math.MaxInt64)
	for _, file := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		raw, err := os.ReadFile(mounted + file) //nolint:gosec // the names above
		if err != nil {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil && n > 0 {
			least = min(least, n)
		}
	}
	if raw, err := os.ReadFile(mounted + "/proc/meminfo"); err == nil { //nolint:gosec // as above
		for line := range strings.Lines(string(raw)) {
			if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
				if kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64); err == nil && kb > 0 {
					least = min(least, kb<<10)
				}
			}
		}
	}
	if least == math.MaxInt64 {
		return 0
	}
	return least
}

// tellGo makes the garbage collector work harder as the process nears four
// fifths of its memory, unless GOMEMLIMIT already says when.
func tellGo(server int64) {
	if os.Getenv("GOMEMLIMIT") == "" && server > 0 {
		debug.SetMemoryLimit(server / 100 * softShare)
	}
}

var figures = []string{"/memory/classes/total:bytes", "/memory/classes/heap/released:bytes", "/gc/heap/allocs:bytes"}

// using is how much memory the process holds now, and how much it has asked
// for since it started.
func using() (held, asked int64) {
	samples := make([]metrics.Sample, len(figures))
	for i, name := range figures {
		samples[i].Name = name
	}
	metrics.Read(samples)
	n := func(i int) int64 { return int64(min(samples[i].Value.Uint64(), math.MaxInt64)) } //nolint:gosec // bounded here
	return n(0) - n(1), n(2)
}
