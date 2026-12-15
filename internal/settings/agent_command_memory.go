package settings

import (
	"encoding/json"
	"fmt"
	"sync"
	"syscall"

	"github.com/cplieger/marotte/internal/memlimit"
)

// KeyAgentCommandMemoryMiB is the data size limit in MiB on each process of an agent command (internal/agentshell):
// absent is DefaultAgentCommandMemoryMiB, 0 turns it off, otherwise validAgentCommandMemoryMiB's range. It applies
// when the engine restarts.
const KeyAgentCommandMemoryMiB = "agent_command_memory_mib"

// The bounds of KeyAgentCommandMemoryMiB's nonzero values: 4 TiB is past any machine, so the top only refuses a typo.
const (
	minAgentCommandMemoryMiB = 1024
	maxAgentCommandMemoryMiB = 4 << 20
)

// agentCommandMemoryCeilingMiB leaves the largest measured everyday process, a 7 GiB WebKit page, twice its peak;
// Go builds, tests and linters stay under 4.5 GiB.
const agentCommandMemoryCeilingMiB = 16 << 10

// machineMemory is the memory marotte may use, in bytes: the container's limit, else the host's RAM, else 0.
func machineMemory() uint64 {
	if limit, _ := memlimit.Limit(); limit > 0 {
		return uint64(limit)
	}
	var si syscall.Sysinfo_t
	if syscall.Sysinfo(&si) != nil {
		return 0
	}
	return si.Totalram * uint64(si.Unit)
}

// DefaultAgentCommandMemoryMiB is agentCommandMemoryCeilingMiB, or half of machineMemory when that is less, so on a
// small machine one runaway command leaves the other half to the engine, marotte and the host; never below the
// setting's 1024 MiB minimum, which is all of a 1 GiB machine.
var DefaultAgentCommandMemoryMiB = sync.OnceValue(func() int { return defaultAgentCommandMemoryMiB(machineMemory()) })

func defaultAgentCommandMemoryMiB(memory uint64) int {
	half := int(memory >> 21)
	if half <= 0 {
		return agentCommandMemoryCeilingMiB
	}
	return max(minAgentCommandMemoryMiB, min(agentCommandMemoryCeilingMiB, half))
}

// validAgentCommandMemoryMiB reports whether mib is off (0) or inside the bounds.
func validAgentCommandMemoryMiB(mib int) bool {
	return mib == 0 || (mib >= minAgentCommandMemoryMiB && mib <= maxAgentCommandMemoryMiB)
}

// AgentCommandMemoryMiBIn is the limit d sets: the default for an absent value or one the setting refuses.
func AgentCommandMemoryMiBIn(d Document) int {
	if mib := LookupOr(d, KeyAgentCommandMemoryMiB, -1); validAgentCommandMemoryMiB(mib) {
		return mib
	}
	return DefaultAgentCommandMemoryMiB()
}

func validateAgentCommandMemoryMiB(raw json.RawMessage) error {
	var mib int
	if decodeInto(&mib, raw) != nil || !validAgentCommandMemoryMiB(mib) {
		return fmt.Errorf("%s must be 0 (off) or from %d to %d MiB", KeyAgentCommandMemoryMiB,
			minAgentCommandMemoryMiB, maxAgentCommandMemoryMiB)
	}
	return nil
}
