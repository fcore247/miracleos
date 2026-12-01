package main

import (
	"context"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"os/exec"
	"strconv"
	"time"
)

func newSetupWiFi() (*gtk.Box, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	output, _ := exec.CommandContext(ctx, "nmcli", "--colors", "no", "-t", "-f", "DEVICE,TYPE", "device", "status").Output()
	cancel()
	device := setupWiFiDevice(string(output))
	box, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 12)
	if device == "" {
		return box, false
	}
	networks, _ := gtk.ComboBoxTextNew()
	box.PackStart(networks, false, false, 0)
	password, _ := gtk.EntryNew()
	password.SetVisibility(false)
	password.SetInputPurpose(gtk.INPUT_PURPOSE_PASSWORD)
	password.SetPlaceholderText("WLAN-Passwort")
	menuClass(password, "setup-entry")
	box.PackStart(password, false, false, 0)
	note := settingsText("WLAN-Netze werden gesucht …")
	box.PackStart(note, false, false, 0)
	controls, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 12)
	box.PackStart(controls, false, false, 0)
	var choices []setupAccessPoint
	alive, busy := true, false
	box.Connect("destroy", func() { alive = false })
	var scan, connect *gtk.Button
	setBusy := func(value bool) {
		busy = value
		scan.SetSensitive(!value)
		connect.SetSensitive(!value)
		networks.SetSensitive(!value)
		password.SetSensitive(!value)
	}
	refresh := func(enable bool) {
		if busy {
			return
		}
		setBusy(true)
		note.SetText("WLAN-Netze werden gesucht …")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if enable {
				_ = exec.CommandContext(ctx, "nmcli", "radio", "wifi", "on").Run()
			}
			raw, err := exec.CommandContext(ctx, "nmcli", "--colors", "no", "-t", "-f", "BSSID,SSID,SECURITY,SIGNAL", "device", "wifi", "list", "ifname", device, "--rescan", "auto").Output()
			points := setupAccessPoints(string(raw))
			glib.IdleAdd(func() {
				if !alive {
					return
				}
				setBusy(false)
				choices = points
				networks.RemoveAll()
				for _, p := range choices {
					security := p.security
					if security == "" || security == "--" {
						security = "Offen"
					}
					networks.AppendText(p.ssid + " · " + security + " · " + strconv.Itoa(p.signal) + " %")
				}
				if len(choices) > 0 {
					networks.SetActive(0)
					note.SetText("Wähle dein WLAN und verbinde dich.")
				} else if err != nil {
					note.SetText("WLAN-Suche fehlgeschlagen. Prüfe, ob WLAN eingeschaltet ist.")
				} else {
					note.SetText("Kein WLAN gefunden. Du kannst erneut suchen oder später verbinden.")
				}
			})
		}()
	}
	scan = settingsButton("WLAN einschalten und suchen", func() { refresh(true) })
	controls.PackStart(scan, false, false, 0)
	connect = settingsButton("Verbinden", func() {
		index := networks.GetActive()
		if busy || index < 0 || index >= len(choices) {
			return
		}
		point := choices[index]
		security, err := scannedWiFiSecurity(point.security)
		if err != nil {
			note.SetText("Dieses WLAN benötigt zusätzliche Einstellungen. Verwende später die erweiterten Netzwerkprofile.")
			return
		}
		secret, _ := password.GetText()
		if security == wifiOpen || security == wifiOWE {
			secret = ""
		}
		password.SetText("")
		setBusy(true)
		note.SetText("Verbindung wird hergestellt …")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			err := connectSettingsWiFi(ctx, wifiConnectRequest{device: device, ssid: point.ssid, bssid: point.bssid, security: security, password: secret})
			glib.IdleAdd(func() {
				if !alive {
					return
				}
				setBusy(false)
				if err == errWiFiSave {
					note.SetText(err.Error())
				} else if err != nil {
					note.SetText("Verbindung fehlgeschlagen. Prüfe dein WLAN-Passwort und versuche es erneut.")
				} else {
					note.SetText("Verbunden mit " + point.ssid + ". Du kannst weitergehen.")
				}
			})
		}()
	})
	controls.PackStart(connect, false, false, 0)
	refresh(false)
	return box, true
}
