package main

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

func (ui *settingsUI) wifiDialog(finished func()) {
	win, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	win.SetTitle("WLAN verbinden")
	win.SetTransientFor(ui.win)
	win.SetDestroyWithParent(true)
	win.SetModal(true)
	win.SetDefaultSize(480, 400)
	root, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)
	menuClass(root, "fm-shell")
	menuClass(root, "glass-dialog")
	root.PackStart(glassDialogHeader(win, "WLAN verbinden"), false, false, 0)
	body, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 10)
	menuClass(body, "fm-dialog")
	root.PackStart(body, true, true, 0)
	win.Add(root)
	body.PackStart(menuLabel("Ein WLAN auswählen", "dialog-heading"), false, false, 0)
	networks, _ := gtk.ComboBoxTextNew()
	networks.SetTooltipText("Gefundene WLAN-Netze")
	body.PackStart(networks, false, false, 0)
	hidden, _ := gtk.CheckButtonNewWithLabel("Verstecktes WLAN manuell hinzufügen")
	body.PackStart(hidden, false, false, 0)
	ssid, _ := gtk.EntryNew()
	ssid.SetPlaceholderText("WLAN-Name (SSID)")
	ssid.SetNoShowAll(true)
	body.PackStart(ssid, false, false, 0)
	security, _ := gtk.ComboBoxTextNew()
	security.SetTooltipText("Sicherheit des versteckten WLANs")
	security.SetNoShowAll(true)
	for _, item := range []struct{ id, label string }{{wifiPSK, "WPA / WPA2 Personal"}, {wifiSAE, "WPA3 Personal"}, {wifiOpen, "Offen (kein Passwort)"}, {wifiOWE, "Enhanced Open (OWE)"}, {wifiWEP, "WEP (veraltet)"}} {
		security.Append(item.id, item.label)
	}
	security.SetActive(0)
	body.PackStart(security, false, false, 0)
	password, _ := gtk.EntryNew()
	password.SetVisibility(false)
	password.SetInputPurpose(gtk.INPUT_PURPOSE_PASSWORD)
	password.SetPlaceholderText("WLAN-Passwort")
	body.PackStart(password, false, false, 0)

	status := settingsText("WLAN-Adapter wird gesucht …")
	body.PackStart(status, false, false, 0)
	var choices []setupAccessPoint
	device := ""
	alive, busy := true, false
	ctx, cancel := context.WithCancel(context.Background())
	win.Connect("destroy", func() {
		alive = false
		password.SetText("")
		cancel()
		if finished != nil && ui.alive {
			finished()
		}
	})

	current := func() (wifiConnectRequest, error) {
		request := wifiConnectRequest{device: device, hidden: hidden.GetActive()}
		if request.hidden {
			request.ssid, _ = ssid.GetText()
			request.security = security.GetActiveID()
		} else if index := networks.GetActive(); index >= 0 && index < len(choices) {
			request.ssid, request.bssid = choices[index].ssid, choices[index].bssid
			var err error
			request.security, err = scannedWiFiSecurity(choices[index].security)
			if err != nil {
				return request, err
			}
		}
		if request.security != wifiOpen && request.security != wifiOWE {
			request.password, _ = password.GetText()
		}
		return request, nil
	}

	var scan, connect *gtk.Button
	updateControls := func() {
		manual := hidden.GetActive()
		ssid.SetVisible(manual)
		security.SetVisible(manual)
		scan.SetSensitive(!busy)
		hidden.SetSensitive(!busy && device != "")
		ssid.SetSensitive(!busy)
		security.SetSensitive(!busy)
		networks.SetSensitive(!busy && !manual && len(choices) > 0)
		ready := !busy && device != "" && (manual || networks.GetActive() >= 0)
		request, err := current()
		password.SetSensitive(ready && err == nil && request.security != wifiOpen && request.security != wifiOWE)
		connect.SetSensitive(ready)
	}

	refresh := func(enable bool) {
		if busy {
			return
		}
		busy = true
		updateControls()
		status.SetText("WLAN-Netze werden gesucht …")
		go func() {
			scanCtx, stop := context.WithTimeout(ctx, 22*time.Second)
			defer stop()
			raw, detectErr := exec.CommandContext(scanCtx, "nmcli", "--colors", "no", "-t", "-f", "DEVICE,TYPE", "device", "status").Output()
			found := setupWiFiDevice(string(raw))
			var points []setupAccessPoint
			var radioErr, scanErr error
			if found != "" {
				rescan := "auto"
				if enable {
					radioErr = exec.CommandContext(scanCtx, "nmcli", "radio", "wifi", "on").Run()
					rescan = "yes"
				}
				if radioErr == nil {
					out, err := exec.CommandContext(scanCtx, "nmcli", "--colors", "no", "-t", "-f", "BSSID,SSID,SECURITY,SIGNAL", "device", "wifi", "list", "ifname", found, "--rescan", rescan).Output()
					points, scanErr = setupAccessPoints(string(out)), err
				}
			}
			glib.IdleAdd(func() {
				if !alive {
					return
				}
				device, choices = found, points
				networks.RemoveAll()
				for _, point := range choices {
					label := point.security
					if label == "--" || label == "" {
						label = "Offen"
					}
					networks.AppendText(point.ssid + " · " + label + " · " + strconv.Itoa(point.signal) + " %")
				}
				if len(choices) > 0 {
					networks.SetActive(0)
				}
				switch {
				case detectErr != nil:
					status.SetText("NetworkManager ist momentan nicht erreichbar.")
				case device == "":
					status.SetText("Kein WLAN-Adapter erkannt. Falls dein Laptop einen hat, prüfe den WLAN-Schalter und die Firmware.")
				case radioErr != nil || scanErr != nil:
					status.SetText("WLAN-Suche fehlgeschlagen. Prüfe den WLAN-Schalter oder den Flugmodus.")
				case len(choices) == 0:
					status.SetText("Keine sichtbaren WLANs gefunden. Du kannst einen versteckten WLAN-Namen eingeben.")
				default:
					status.SetText("Wähle ein Netz aus. Bei einem bereits gespeicherten sichtbaren WLAN kann das Passwort leer bleiben.")
				}
				busy = false
				updateControls()
			})
		}()
	}

	scan = settingsButton("WLAN einschalten und suchen", func() { refresh(true) })
	connect = dialogAction("Verbinden", "network-wireless-symbolic", "", true, func() {
		if busy || device == "" {
			return
		}
		request, err := current()
		if err != nil {
			status.SetText(err.Error())
			return
		}
		if request.ssid == "" {
			status.SetText(errWiFiSSID.Error())
			return
		}
		password.SetText("")
		busy = true
		updateControls()
		status.SetText("Verbindung wird hergestellt …")
		go func() {
			connectCtx, stop := context.WithTimeout(ctx, 45*time.Second)
			defer stop()
			err := connectSettingsWiFi(connectCtx, request)
			glib.IdleAdd(func() {
				if !alive {
					return
				}
				busy = false
				updateControls()
				switch {
				case err == nil:
					status.SetText("Verbunden mit " + request.ssid + ". Das WLAN ist gespeichert.")
				case errors.Is(err, errWiFiSSID), errors.Is(err, errWiFiSecret), errors.Is(err, errWiFiSave):
					status.SetText(err.Error())
				default:
					status.SetText("Verbindung fehlgeschlagen. Prüfe WLAN-Name, Passwort und Signal. Bei einem gespeicherten Profil kannst du das aktuelle Passwort erneut eingeben.")
				}
			})
		}()
	})
	body.PackStart(scan, false, false, 0)
	body.PackStart(connect, false, false, 0)
	body.PackStart(settingsButton("Erweiterte Netzwerkprofile …", func() {
		cmd := exec.Command("nm-connection-editor")
		if err := cmd.Start(); err != nil {
			status.SetText("Die erweiterten Netzwerkprofile sind nicht verfügbar.")
			return
		}
		go func() { _ = cmd.Wait() }()
		win.Destroy()
	}), false, false, 0)
	body.PackStart(dialogAction("Schließen", "", "Esc", false, win.Destroy), false, false, 0)
	changed := func() { password.SetText(""); updateControls() }
	networks.Connect("changed", changed)
	hidden.Connect("toggled", changed)
	security.Connect("changed", changed)
	dialogEscape(win)
	win.ShowAll()
	refresh(false)
}
