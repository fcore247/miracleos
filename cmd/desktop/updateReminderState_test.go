package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPendingUpdateReminder(t *testing.T) {
	// Exercise the status JSON passed from the signed updater to the desktop.
	const status = `{"state":"available","installed":"Old","installed_sequence":3,"available":"New","available_since":"2026-10-28T07:05:00+00:00","automatic":false}`
	var verified systemUpdateStatus
	if err := json.Unmarshal([]byte(status), &verified); err != nil {
		t.Fatal(err)
	}
	since, _ := time.Parse(time.RFC3339, verified.AvailableSince)
	now := since.Add(updateReminderAge)
	key := "3:2026-10-28T07:05:00Z"
	for _, tc := range []struct {
		name, state, title, stamp string
		at                        time.Time
		want                      string
	}{
		{"not due", "available", "New", verified.AvailableSince, now.Add(-time.Millisecond), ""},
		{"due while paused", "available", "New", verified.AvailableSince, now, key},
		{"offline after verification", "error", "New", verified.AvailableSince, now, key},
		{"newer release does not repeat the same reminder", "available", "Even newer", verified.AvailableSince, now, key},
		{"checking", "checking", "New", verified.AvailableSince, now, ""},
		{"downloading", "downloading", "New", verified.AvailableSince, now, ""},
		{"installed", "installed", "New", verified.AvailableSince, now, ""},
		{"no update", "available", "", verified.AvailableSince, now, ""},
		{"unverified age", "error", "New", "", now, ""},
		{"invalid timestamp", "available", "New", "old", now, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := verified
			state.State, state.Available, state.AvailableSince = tc.state, tc.title, tc.stamp
			if got := pendingUpdateReminder(state, tc.at); got != tc.want {
				t.Fatalf("got %q; want %q", got, tc.want)
			}
		})
	}
}
