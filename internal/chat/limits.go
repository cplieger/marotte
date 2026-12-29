package chat

import (
	"errors"
	"log/slog"

	"github.com/cplieger/marotte/internal/memlimit"
)

// containerMemLimit is the limit the cap derives from; a var for fixtures.
var containerMemLimit = memlimit.Limit

// memLimitDivisor: serving a capped chat costs several times its bytes. On go1.27.0 a 33,551,470-byte chat took
// HeapSys to 2.73x and writeChat's MarshalIndent to 7.85x, so L/32 peaks near a quarter of the limit; 1 GiB gives
// 32 MiB. minChatLogCap is the small-container floor: 8 MiB, peaking near 63 MB on a write.
const (
	memLimitDivisor = 32
	minChatLogCap   = 8 << 20
)

// chatLogCap is the byte cap of one log, 0 for unlimited, the live path in a container whose memory.max is "max".
type chatLogCap int64

func (c chatLogCap) unlimited() bool { return c <= 0 }

// writeHeadroomFraction is how close to the cap a successful append may land before it is reported: the last tenth of
// a log's budget, reported on the save itself.
const writeHeadroomFraction = 10

// errLogTooLarge refuses an entry that would take a log past its cap.
var errLogTooLarge = errors.New("chat: the log is full")

// resolveChatLogCap derives the cap from the container's memory limit and logs it with its signal. Host RAM is not
// read: it is shared. No limit means no cap, since a refused save loses a turn.
func resolveChatLogCap() chatLogCap {
	limit, signal := containerMemLimit()
	if limit <= 0 {
		slog.Info("chat store: no container memory limit; a chat's log is uncapped",
			"signal", signal)
		return 0
	}
	capBytes := max(limit/memLimitDivisor, minChatLogCap)
	slog.Info("chat store: derived the cap of a chat's log from the container memory limit",
		"signal", signal, "limit_bytes", limit, "divisor", memLimitDivisor,
		"floor_bytes", minChatLogCap, "cap_bytes", capBytes)
	return chatLogCap(capBytes)
}
