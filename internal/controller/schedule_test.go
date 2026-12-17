package controller

import (
	"testing"
	"time"
)

func TestBackupScheduleDST(t *testing.T) {
	cases := []struct {
		name    string
		options BackupScheduleOptions
		now     string
		due     string
		next    string
	}{
		{"spring-forward Sunday does not run later that morning", BackupScheduleOptions{Time: "02:30", Timezone: "America/New_York", Weekday: "Sunday"}, "2026-03-08T07:00:00Z", "", "2026-03-15T06:30:00Z"},
		{"fall-back first occurrence", BackupScheduleOptions{Time: "01:30", Timezone: "America/New_York", Weekday: "Sunday"}, "2026-11-01T05:34:00Z", "scheduled-pangolin-20261101", "2026-11-08T06:30:00Z"},
		{"fall-back second occurrence never runs", BackupScheduleOptions{Time: "01:30", Timezone: "America/New_York", Weekday: "Sunday"}, "2026-11-01T06:34:00Z", "", "2026-11-08T06:30:00Z"},
		{"half-hour fall-back first occurrence", BackupScheduleOptions{Time: "01:45", Timezone: "Australia/Lord_Howe"}, "2026-04-04T14:48:00Z", "scheduled-pangolin-20260405", "2026-04-05T15:15:00Z"},
		{"half-hour fall-back second occurrence skipped", BackupScheduleOptions{Time: "01:45", Timezone: "Australia/Lord_Howe"}, "2026-04-04T15:18:00Z", "", "2026-04-05T15:15:00Z"},
		{"grace crosses local midnight; ID stays on prior date", BackupScheduleOptions{Time: "23:58", Timezone: "Asia/Kolkata"}, "2026-12-17T18:31:00Z", "scheduled-pangolin-20261217", "2026-12-18T18:28:00Z"},
		{"selected days skip Thursday", BackupScheduleOptions{Time: "08:00", Timezone: "Asia/Kolkata", Weekdays: "Friday, Wednesday"}, "2026-12-17T02:33:00Z", "", "2026-12-18T02:30:00Z"},
		{"selected Friday is eligible exactly once", BackupScheduleOptions{Time: "08:00", Timezone: "Asia/Kolkata", Weekdays: "Friday,Wednesday"}, "2026-12-18T02:33:00Z", "scheduled-pangolin-20261218", "2026-12-23T02:30:00Z"},
		{"multi-day schedule skips DST gap and uses next selected day", BackupScheduleOptions{Time: "02:30", Timezone: "America/New_York", Weekdays: "Sunday,Tuesday"}, "2026-03-08T07:00:00Z", "", "2026-03-10T06:30:00Z"},
		{"legacy unchanged", BackupScheduleOptions{LegacyDailyUTC: "02:15"}, "2026-12-17T02:19:00Z", "scheduled-pangolin-20261217", "2026-12-18T02:15:00Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			schedule, err := NewBackupSchedule(tc.options)
			if err != nil {
				t.Fatal(err)
			}
			now, err := time.Parse(time.RFC3339, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			if got := schedule.dueID(now); got != tc.due {
				t.Fatalf("due = %q; want %q", got, tc.due)
			}
			if got := schedule.nextSlot(now); got == nil || got.Format(time.RFC3339) != tc.next {
				t.Fatalf("next = %v; want %q", got, tc.next)
			}
		})
	}
}

func TestNamedScheduleRequiresExplicitUnambiguousConfig(t *testing.T) {
	for _, options := range []BackupScheduleOptions{
		{Time: "02:30"},
		{Timezone: "Asia/Kolkata"},
		{Time: "02:30", Timezone: "Local"},
		{Time: "02:30", Timezone: "No/Such_Zone"},
		{Time: "02:30", Timezone: "UTC", Weekday: "Sun"},
		{LegacyDailyUTC: "02:30", Timezone: "UTC"},
		{LegacyDailyUTC: "02:30", Time: "02:30", Timezone: "UTC"},
		{Weekday: "Sunday"},
		{Time: "02:30", Timezone: "UTC", Weekday: "Sunday,Friday"},
		{Time: "02:30", Timezone: "UTC", Weekdays: "Monday,,Friday"},
		{Time: "02:30", Timezone: "UTC", Weekdays: "Monday, Monday"},
		{Time: "02:30", Timezone: "UTC", Weekdays: "Monday,wednesday"},
		{Time: "02:30", Timezone: "UTC", Weekdays: "Monday,Friday", Weekday: "Sunday"},
		{LegacyDailyUTC: "02:30", Weekdays: "Monday,Friday"},
	} {
		if result, err := NewBackupSchedule(options); result != nil || err == nil {
			t.Errorf("accepted %+v without an explicit, valid schedule", options)
		}
	}
}
