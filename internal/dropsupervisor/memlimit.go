//go:build linux && sites_drop

package dropsupervisor

import (
	"fmt"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

const mib = int64(1 << 20)

// guestMemoryBudget holds soft Go heap limits (bytes) for the three Go
// processes sharing a Drop microVM: the supervisor, the Forms backend, and
// Litestream. Zero means leave Go's default uncapped.
type guestMemoryBudget struct {
	Supervisor int64
	Backend    int64
	Litestream int64
}

func readMemTotalBytes() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return parseMemTotalBytes(string(raw))
}

func parseMemTotalBytes(meminfo string) int64 {
	for _, line := range strings.Split(meminfo, "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kb <= 0 {
			return 0
		}
		return kb * 1024
	}
	return 0
}

// memoryBudgetForVM computes soft GOMEMLIMIT budgets when running inside a
// constrained Drop microVM (<= 2 GiB) so supervisor + backend + Litestream stay
// comfortably below the VM RAM ceiling (including 1x / 256 MiB tiers) without
// triggering the Linux OOM killer.
func memoryBudgetForVM(memTotalBytes int64) guestMemoryBudget {
	if memTotalBytes <= 0 || memTotalBytes > 2048*mib {
		return guestMemoryBudget{}
	}
	if memTotalBytes <= 384*mib {
		// 1x (256 MiB) tier: ~208 MiB combined Go soft caps, leaving ~48 MiB
		// for kernel, tmpfs, and SQLite native page cache.
		return guestMemoryBudget{
			Supervisor: 32 * mib,
			Backend:    120 * mib,
			Litestream: 56 * mib,
		}
	}
	// 2x..8x tiers (512 MiB..2 GiB): scale proportionally with headroom.
	return guestMemoryBudget{
		Supervisor: 48 * mib,
		Backend:    (memTotalBytes * 55) / 100,
		Litestream: (memTotalBytes * 15) / 100,
	}
}

func applySupervisorMemoryLimit(budget guestMemoryBudget) {
	if os.Getenv("GOMEMLIMIT") != "" || budget.Supervisor <= 0 {
		return
	}
	debug.SetMemoryLimit(budget.Supervisor)
}

func withMemoryLimit(env []string, limitBytes int64) []string {
	if limitBytes <= 0 {
		return env
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOMEMLIMIT=") && len(kv) > len("GOMEMLIMIT=") {
			return env
		}
	}
	return append(env, fmt.Sprintf("GOMEMLIMIT=%dMiB", max(1, limitBytes/mib)))
}
