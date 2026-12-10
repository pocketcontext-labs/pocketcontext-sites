//go:build linux && sites_drop

package dropsupervisor

import "testing"

func TestParseMemTotalBytes(t *testing.T) {
	sample := "MemTotal:         249856 kB\nMemFree:          180000 kB\n"
	got := parseMemTotalBytes(sample)
	want := int64(249856) * 1024
	if got != want {
		t.Fatalf("parseMemTotalBytes = %d, want %d", got, want)
	}
	if parseMemTotalBytes("invalid") != 0 {
		t.Fatalf("expected 0 for malformed meminfo")
	}
}

func TestMemoryBudgetForVM(t *testing.T) {
	b1x := memoryBudgetForVM(256 * mib)
	if b1x.Supervisor != 32*mib || b1x.Backend != 120*mib || b1x.Litestream != 56*mib {
		t.Fatalf("unexpected 1x budget: %+v", b1x)
	}
	total1x := b1x.Supervisor + b1x.Backend + b1x.Litestream
	if total1x >= 240*mib {
		t.Fatalf("1x combined Go limit %d MiB leaves too little headroom in 256 MiB VM", total1x/mib)
	}

	b2x := memoryBudgetForVM(512 * mib)
	if b2x.Backend <= b1x.Backend || b2x.Litestream <= b1x.Litestream {
		t.Fatalf("expected 2x budget to scale above 1x: %+v", b2x)
	}

	bHost := memoryBudgetForVM(8192 * mib)
	if bHost != (guestMemoryBudget{}) {
		t.Fatalf("expected no forced cap on large dev host: %+v", bHost)
	}
}

func TestWithMemoryLimitRespectsExplicitEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin"}
	out := withMemoryLimit(base, 120*mib)
	found := false
	for _, kv := range out {
		if kv == "GOMEMLIMIT=120MiB" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected GOMEMLIMIT=120MiB in %v", out)
	}

	explicit := []string{"PATH=/usr/bin", "GOMEMLIMIT=200MiB"}
	out2 := withMemoryLimit(explicit, 120*mib)
	if len(out2) != len(explicit) {
		t.Fatalf("expected explicit GOMEMLIMIT to be preserved: %v", out2)
	}
}
