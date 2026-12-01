// Package hours evaluates cafe opening_hours in the cafe's own IANA timezone,
// matching web/lib/hours.ts semantics 1:1.
package hours

import (
	"regexp"
	"strconv"
	"sync"
	"time"
)

// DayHours represents a single day's wall-clock window in cafe-local time.
// Windows are [Open, Close); Close <= Open spans midnight, Close == Open means 24h.
type DayHours struct {
	Open  string `json:"open"`
	Close string `json:"close"`
}

// WeeklyHours maps lowercase 3-letter day keys (sun..sat) to optional DayHours.
// A nil entry denotes an explicitly closed day.
type WeeklyHours map[string]*DayHours

var (
	dayKeys     = [7]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	validDaySet = map[string]struct{}{
		"sun": {}, "mon": {}, "tue": {}, "wed": {}, "thu": {}, "fri": {}, "sat": {},
	}
	wallClockRe = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)

	locMu    sync.RWMutex
	locCache = map[string]*time.Location{}
)

// parseWallClock parses "HH:MM" (00:00..23:59) into minutes since midnight.
func parseWallClock(value string) (int, bool) {
	m := wallClockRe.FindStringSubmatch(value)
	if m == nil {
		return 0, false
	}
	h, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil || h > 23 || min > 59 {
		return 0, false
	}
	return h*60 + min, true
}

func loadLocation(tz string) (*time.Location, bool) {
	if tz == "" {
		return nil, false
	}
	locMu.RLock()
	loc, ok := locCache[tz]
	locMu.RUnlock()
	if ok {
		return loc, true
	}

	loaded, err := time.LoadLocation(tz)
	if err != nil {
		return nil, false
	}

	locMu.Lock()
	locCache[tz] = loaded
	locMu.Unlock()
	return loaded, true
}

// IsValidWeeklyHours validates that every key is a valid weekday (sun..sat) and
// every non-nil entry carries valid "HH:MM" open/close strings.
func IsValidWeeklyHours(wh WeeklyHours) bool {
	if wh == nil {
		return false
	}
	for k, entry := range wh {
		if _, ok := validDaySet[k]; !ok {
			return false
		}
		if entry == nil {
			continue
		}
		if _, ok := parseWallClock(entry.Open); !ok {
			return false
		}
		if _, ok := parseWallClock(entry.Close); !ok {
			return false
		}
	}
	return true
}

// windowCovers reports whether [open, close) covers minutes since midnight.
// close == open means open 24h; close < open covers [open, 24:00) on the same day.
func windowCovers(openMin, closeMin, minutes int) bool {
	if closeMin == openMin {
		return true
	}
	if closeMin > openMin {
		return minutes >= openMin && minutes < closeMin
	}
	return minutes >= openMin
}

// IsOpenAt evaluates whether a cafe with hours in IANA timezone tz is open at instant.
// Returns nil when hours or tz are missing/invalid or a relevant day entry is corrupt.
func IsOpenAt(wh WeeklyHours, tz string, instant time.Time) *bool {
	if wh == nil || tz == "" || instant.IsZero() {
		return nil
	}
	loc, ok := loadLocation(tz)
	if !ok {
		return nil
	}

	local := instant.In(loc)
	dayIdx := int(local.Weekday()) // Sunday=0..Saturday=6 matches dayKeys
	todayKey := dayKeys[dayIdx]
	yesterdayKey := dayKeys[(dayIdx+6)%7]
	minutes := local.Hour()*60 + local.Minute()

	if today := wh[todayKey]; today != nil {
		openMin, okOpen := parseWallClock(today.Open)
		closeMin, okClose := parseWallClock(today.Close)
		if !okOpen || !okClose {
			return nil
		}
		if windowCovers(openMin, closeMin, minutes) {
			t := true
			return &t
		}
	}

	if prev := wh[yesterdayKey]; prev != nil {
		openMin, okOpen := parseWallClock(prev.Open)
		closeMin, okClose := parseWallClock(prev.Close)
		if !okOpen || !okClose {
			return nil
		}
		if closeMin < openMin && minutes < closeMin {
			t := true
			return &t
		}
	}

	f := false
	return &f
}

// ClosingTimeToday returns today's closing wall-clock ("HH:MM", cafe-local) when the
// cafe is open in a bounded window, or "" when closed, 24h/overnight-unbounded, or unknown.
func ClosingTimeToday(wh WeeklyHours, tz string, instant time.Time) string {
	open := IsOpenAt(wh, tz, instant)
	if open == nil || !*open {
		return ""
	}
	loc, ok := loadLocation(tz)
	if !ok {
		return ""
	}

	local := instant.In(loc)
	dayIdx := int(local.Weekday())
	todayKey := dayKeys[dayIdx]
	yesterdayKey := dayKeys[(dayIdx+6)%7]
	minutes := local.Hour()*60 + local.Minute()

	if today := wh[todayKey]; today != nil {
		openMin, okOpen := parseWallClock(today.Open)
		closeMin, okClose := parseWallClock(today.Close)
		if !okOpen || !okClose {
			return ""
		}
		if windowCovers(openMin, closeMin, minutes) {
			if closeMin > openMin {
				return today.Close
			}
			return ""
		}
	}

	if prev := wh[yesterdayKey]; prev != nil {
		openMin, okOpen := parseWallClock(prev.Open)
		closeMin, okClose := parseWallClock(prev.Close)
		if okOpen && okClose && closeMin < openMin && minutes < closeMin {
			return prev.Close
		}
	}
	return ""
}
