package main

import (
	"strconv"
	"time"
)

const updateReminderAge = 30 * 24 * time.Hour

type systemUpdateStatus struct {
	State             string `json:"state"`
	Installed         string `json:"installed"`
	InstalledSequence int64  `json:"installed_sequence"`
	Available         string `json:"available"`
	AvailableSince    string `json:"available_since"`
	Message           string `json:"message"`
	Checked           string `json:"checked"`
	Automatic         bool   `json:"automatic"`
}

// Only remind about a verified, still-outstanding release. An offline/error
// state may carry the last verified availability; active checks/downloads do
// not interrupt the user with a popup.
func pendingUpdateReminder(status systemUpdateStatus, now time.Time) string {
	if (status.State != "available" && status.State != "error") || status.Available == "" || status.Installed == "" {
		return ""
	}
	since, err := time.Parse(time.RFC3339Nano, status.AvailableSince)
	if err != nil || now.Sub(since) < updateReminderAge {
		return ""
	}
	return strconv.FormatInt(status.InstalledSequence, 10) + ":" + since.UTC().Format(time.RFC3339Nano)
}
