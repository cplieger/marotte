package rule

import (
	"sync/atomic"
	"time"
)

// zone is the time zone the rules go by, nil for the server's own clock.
var zone atomic.Pointer[time.Location]

// SetZone lets every time trigger, window and daily limit go by loc from now on, and reports whether that is another
// zone than before.
func SetZone(loc *time.Location) (moved bool) {
	if Zone().String() == loc.String() {
		return false
	}
	zone.Store(loc)
	return true
}

// Zone is the time zone the rules go by.
func Zone() *time.Location {
	if loc := zone.Load(); loc != nil {
		return loc
	}
	return time.Local
}

// Now is this moment in Zone.
func Now() time.Time { return time.Now().In(Zone()) }

// ZoneName names at's zone as an editor shows it: its IANA name, or its abbreviation when the process read
// /etc/localtime and Go names the zone only "Local".
func ZoneName(at time.Time) string {
	if name := at.Location().String(); name != "Local" {
		return name
	}
	abbr, _ := at.Zone()
	return abbr
}
