package main

import "time"

func settingsClockInformation() string {
	status := settingsCommand("timedatectl", "status")
	return time.Now().Format("02.01.2006 · 15:04") +
		"\n\nDatum und Uhrzeit werden bei bestehender Internetverbindung automatisch abgeglichen, wenn der NTP-Dienst aktiv ist. Nach dem Verbinden bei Bedarf erneut prüfen. Offline hängt das Datum von der Hardware-Uhr ab." +
		"\n\n" + status
}
