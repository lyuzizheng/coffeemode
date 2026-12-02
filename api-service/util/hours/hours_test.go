package hours_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/util/hours"
)

func boolPtr(b bool) *bool { return &b }

func TestIsValidWeeklyHours(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   hours.WeeklyHours
		want bool
	}{
		{"nil map", nil, false},
		{"empty map", hours.WeeklyHours{}, true},
		{"valid with closed day", hours.WeeklyHours{
			"mon": {Open: "09:00", Close: "18:00"},
			"sun": nil,
		}, true},
		{"invalid day key", hours.WeeklyHours{"monday": {Open: "09:00", Close: "18:00"}}, false},
		{"invalid hour 24:00", hours.WeeklyHours{"mon": {Open: "09:00", Close: "24:00"}}, false},
		{"invalid minute 09:60", hours.WeeklyHours{"mon": {Open: "09:60", Close: "18:00"}}, false},
		{"garbage format", hours.WeeklyHours{"mon": {Open: "9am", Close: "5pm"}}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, hours.IsValidWeeklyHours(tc.in))
		})
	}
}

func TestIsOpenAt(t *testing.T) {
	t.Parallel()

	// 2026-06-15 is a Monday.
	// 01:30 UTC == 09:30 Asia/Singapore (UTC+8).
	monMorningSG := time.Date(2026, 6, 15, 1, 30, 0, 0, time.UTC)
	// 10:00 UTC == 18:00 Asia/Singapore (exclusive close boundary).
	monCloseSG := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	// 17:30 UTC Sunday == 01:30 Monday Asia/Singapore (overnight spillover from Sun 20:00-02:00).
	monEarlySG := time.Date(2026, 6, 14, 17, 30, 0, 0, time.UTC)

	standard := hours.WeeklyHours{
		"mon": {Open: "09:00", Close: "18:00"},
		"sun": {Open: "20:00", Close: "02:00"},
	}

	cases := []struct {
		name    string
		wh      hours.WeeklyHours
		tz      string
		instant time.Time
		want    *bool
	}{
		{"open inside window", standard, "Asia/Singapore", monMorningSG, boolPtr(true)},
		{"closed at exact close boundary [open, close)", standard, "Asia/Singapore", monCloseSG, boolPtr(false)},
		{"open via yesterday overnight spillover", standard, "Asia/Singapore", monEarlySG, boolPtr(true)},
		{"24h open (open == close)", hours.WeeklyHours{"mon": {Open: "00:00", Close: "00:00"}}, "Asia/Singapore", monCloseSG, boolPtr(true)},
		{"explicit closed day", hours.WeeklyHours{"mon": nil}, "Asia/Singapore", monMorningSG, boolPtr(false)},
		{"missing tz yields nil", standard, "", monMorningSG, nil},
		{"invalid tz yields nil", standard, "Mars/Olympus", monMorningSG, nil},
		{"nil hours yields nil", nil, "Asia/Singapore", monMorningSG, nil},
		{"corrupt day entry yields nil", hours.WeeklyHours{"mon": {Open: "bad", Close: "18:00"}}, "Asia/Singapore", monMorningSG, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := hours.IsOpenAt(tc.wh, tc.tz, tc.instant)
			if tc.want == nil {
				assert.Nil(t, got)
			} else {
				require.NotNil(t, got)
				assert.Equal(t, *tc.want, *got)
			}
		})
	}
}

func TestClosingTimeToday(t *testing.T) {
	t.Parallel()

	monMorningSG := time.Date(2026, 6, 15, 1, 30, 0, 0, time.UTC)
	monEarlySG := time.Date(2026, 6, 14, 17, 30, 0, 0, time.UTC)

	wh := hours.WeeklyHours{
		"mon": {Open: "09:00", Close: "18:00"},
		"sun": {Open: "20:00", Close: "02:00"},
	}
	assert.Equal(t, "18:00", hours.ClosingTimeToday(wh, "Asia/Singapore", monMorningSG))
	assert.Equal(t, "02:00", hours.ClosingTimeToday(wh, "Asia/Singapore", monEarlySG))

	wh24 := hours.WeeklyHours{"mon": {Open: "00:00", Close: "00:00"}}
	assert.Equal(t, "", hours.ClosingTimeToday(wh24, "Asia/Singapore", monMorningSG))
}
