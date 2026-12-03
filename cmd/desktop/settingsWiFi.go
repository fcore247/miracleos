package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"
)

type settingsWiFiPage struct {
	*gtk.ScrolledWindow
	networks             *gtk.ListBox
	secretBox, manualBox *gtk.Box
	secret               *gtk.Entry
	manualToggle         *gtk.ToggleButton
}

func newSettingsWiFiPage(preferences systemPreferences) *settingsWiFiPage {
	scroll, _ := gtk.ScrolledWindowNew(nil, nil)
	scroll.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	menuClass(scroll, "wifi-settings")
	if preferences.Dark {
		menuClass(scroll, "wifi-dark")
	}
	css := wifiPageCSS(preferences.Accent)
	if screen, err := gdk.ScreenGetDefault(); err == nil {
		if provider, err := gtk.CssProviderNew(); err == nil && provider.LoadFromData(css) == nil {
			gtk.AddProviderForScreen(screen, provider, gtk.STYLE_PROVIDER_PRIORITY_USER+2)
			scroll.Connect("destroy", func() { gtk.RemoveProviderForScreen(screen, provider) })
		}
	}
	body, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 14)
	menuClass(body, "wifi-body")
	scroll.Add(body)
	body.PackStart(menuLabel("Netzwerk", "wifi-page-title"), false, false, 0)

	hero, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 16)
	menuClass(hero, "wifi-hero")
	hero.PackStart(wifiIcon("network-wireless-symbolic", "wifi-hero-icon", 28), false, false, 0)
	intro, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 4)
	intro.PackStart(menuLabel("Mit WLAN verbinden", "wifi-hero-title"), false, false, 0)
	intro.PackStart(wifiText("Wähle ein Netz aus oder füge es manuell hinzu."), false, false, 0)
	hero.PackStart(intro, true, true, 0)
	body.PackStart(hero, false, false, 0)

	chooser, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 8)
	chooser.PackStart(menuLabel("Verfügbare Netzwerke", "wifi-heading"), true, true, 0)
	body.PackStart(chooser, false, false, 0)
	networks, _ := gtk.ListBoxNew()
	networks.SetSelectionMode(gtk.SELECTION_SINGLE)
	menuClass(networks, "wifi-list")
	listScroll, _ := gtk.ScrolledWindowNew(nil, nil)
	listScroll.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	listScroll.SetPropagateNaturalHeight(true)
	listScroll.SetMaxContentHeight(224)
	listScroll.Add(networks)
	body.PackStart(listScroll, false, false, 0)

	hidden, _ := gtk.ToggleButtonNewWithLabel("+  Verstecktes WLAN hinzufügen")
	menuClass(hidden, "wifi-link")
	hidden.SetHAlign(gtk.ALIGN_START)
	body.PackStart(hidden, false, false, 0)
	manual, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 8)
	body.PackStart(manual, false, false, 0)
	ssid, _ := gtk.EntryNew()
	ssid.SetPlaceholderText("WLAN-Name (SSID)")
	ssid.SetTooltipText("WLAN-Name (SSID)")
	ssid.SetMaxLength(32)
	manual.PackStart(ssid, false, false, 0)
	security, _ := gtk.ComboBoxTextNew()
	security.SetTooltipText("Sicherheit des versteckten WLANs")
	for _, item := range []struct{ id, label string }{{wifiPSK, "WPA / WPA2 Personal"}, {wifiSAE, "WPA3 Personal"}, {wifiOpen, "Offen (kein Passwort)"}, {wifiOWE, "Enhanced Open (OWE)"}, {wifiWEP, "WEP (veraltet)"}} {
		security.Append(item.id, item.label)
	}
	security.SetActive(0)
	manual.PackStart(security, false, false, 0)
	manual.ShowAll()
	manual.SetNoShowAll(true)
	manual.Hide()

	credentials, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 6)
	passwordLabel := menuLabel("WLAN-Passwort", "wifi-heading")
	credentials.PackStart(passwordLabel, false, false, 0)
	password, _ := gtk.EntryNew()
	password.SetVisibility(false)
	password.SetInputPurpose(gtk.INPUT_PURPOSE_PASSWORD)
	password.SetPlaceholderText("WLAN-Passwort eingeben")
	password.SetMaxLength(256)
	password.SetIconFromIconName(gtk.ENTRY_ICON_PRIMARY, "changes-prevent-symbolic")
	password.SetIconFromIconName(gtk.ENTRY_ICON_SECONDARY, "view-reveal-symbolic")
	password.SetIconTooltipText(gtk.ENTRY_ICON_SECONDARY, "Passwort anzeigen oder verbergen")
	password.Connect("icon-release", func(_ *gtk.Entry, pos gtk.EntryIconPosition) {
		if pos == gtk.ENTRY_ICON_SECONDARY {
			password.SetVisibility(!password.GetVisibility())
		}
	})
	credentials.PackStart(password, false, false, 0)
	passwordHint := wifiText("Bei einem gespeicherten Netz kannst du das Feld leer lassen.")
	credentials.PackStart(passwordHint, false, false, 0)
	credentials.ShowAll()
	credentials.SetNoShowAll(true)
	credentials.Hide()
	body.PackStart(credentials, false, false, 0)

	status := wifiText("WLAN-Adapter wird gesucht …")
	menuClass(status, "wifi-status")
	body.PackStart(status, false, false, 0)
	footer, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 10)
	body.PackStart(footer, false, false, 0)

	var choices []setupAccessPoint
	device := ""
	alive, busy := true, false
	ctx, cancel := context.WithCancel(context.Background())
	scroll.Connect("destroy", func() {
		alive = false
		password.SetText("")
		cancel()
	})
	current := func() (wifiConnectRequest, error) {
		request := wifiConnectRequest{device: device, hidden: hidden.GetActive()}
		if request.hidden {
			request.ssid, _ = ssid.GetText()
			request.security = security.GetActiveID()
		} else if row := networks.GetSelectedRow(); row != nil && row.GetIndex() >= 0 && row.GetIndex() < len(choices) {
			point := choices[row.GetIndex()]
			request.ssid, request.bssid = point.ssid, point.bssid
			var err error
			request.security, err = scannedWiFiSecurity(point.security)
			if err != nil {
				return request, err
			}
		}
		if wifiNeedsPassword(request.security) {
			request.password, _ = password.GetText()
		}
		return request, nil
	}

	var scan, connect *gtk.Button
	updateControls := func() {
		hiding := hidden.GetActive()
		manual.SetVisible(hiding)
		scan.SetSensitive(!busy)
		hidden.SetSensitive(!busy && device != "")
		ssid.SetSensitive(!busy)
		security.SetSensitive(!busy)
		networks.SetSensitive(!busy && !hiding && len(choices) > 0)
		request, err := current()
		credentials.SetVisible(err == nil && wifiNeedsPassword(request.security))
		passwordHint.SetVisible(!hiding)
		password.SetSensitive(!busy)
		passwordLabel.SetText("WLAN-Passwort")
		if request.ssid != "" && !hiding {
			passwordLabel.SetText("Passwort für „" + request.ssid + "“")
		}
		connect.SetSensitive(!busy && device != "" && (hiding || request.ssid != ""))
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
			sort.SliceStable(points, func(i, j int) bool { return points[i].signal > points[j].signal })
			glib.IdleAdd(func() {
				if !alive {
					return
				}
				device = found
				for row := networks.GetRowAtIndex(0); row != nil; row = networks.GetRowAtIndex(0) {
					row.Destroy()
				}
				choices = points
				for _, point := range choices {
					networks.Add(wifiNetworkRow(point))
				}
				networks.ShowAll()
				if len(choices) > 0 {
					networks.SelectRow(networks.GetRowAtIndex(0))
				}
				switch {
				case detectErr != nil:
					status.SetText("Der Netzwerkdienst ist momentan nicht erreichbar.")
				case device == "":
					status.SetText("Kein WLAN-Adapter erkannt. Prüfe den WLAN-Schalter am Laptop.")
				case radioErr != nil || scanErr != nil:
					status.SetText("WLAN-Suche fehlgeschlagen. Prüfe WLAN-Schalter oder Flugmodus.")
				case len(choices) == 0:
					status.SetText("Keine sichtbaren WLANs gefunden. Suche erneut oder füge ein verstecktes Netz hinzu.")
				default:
					status.SetText(fmt.Sprintf("%d Netzwerke gefunden", len(choices)))
					if len(choices) == 1 {
						status.SetText("1 Netzwerk gefunden")
					}
				}
				busy = false
				updateControls()
			})
		}()
	}

	scan = settingsButton("Neu suchen", func() { refresh(true) })
	menuClass(scan, "wifi-secondary")
	scan.SetTooltipText("WLAN einschalten und Netzwerke erneut suchen")
	chooser.PackEnd(scan, false, false, 0)
	doConnect := func() {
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
		password.SetVisibility(false)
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
					status.SetText("Verbunden mit „" + request.ssid + "“.")
				case errors.Is(err, errWiFiSSID), errors.Is(err, errWiFiSecret), errors.Is(err, errWiFiSave), errors.Is(err, errWiFiPermission):
					status.SetText(err.Error())
				default:
					status.SetText("Verbindung fehlgeschlagen. Prüfe WLAN-Name, Passwort und Signal.")
				}
			})
		}()
	}
	connect = settingsButton("Verbinden  →", doConnect)
	menuClass(connect, "wifi-connect")
	advanced := settingsButton("Erweiterte Netzwerkprofile", func() {
		cmd := exec.Command("nm-connection-editor")
		if err := cmd.Start(); err != nil {
			status.SetText("Die erweiterten Netzwerkprofile sind nicht verfügbar.")
			return
		}
		go func() { _ = cmd.Wait() }()
	})
	menuClass(advanced, "wifi-link")
	footer.PackStart(advanced, false, false, 0)
	footer.PackEnd(connect, false, false, 0)
	changed := func() { password.SetText(""); password.SetVisibility(false); updateControls() }
	networks.Connect("row-selected", changed)
	hidden.Connect("toggled", changed)
	security.Connect("changed", changed)
	password.Connect("activate", doConnect)
	body.ShowAll()
	refresh(false)
	return &settingsWiFiPage{scroll, networks, credentials, manual, password, hidden}
}

func wifiNeedsPassword(security string) bool {
	return security == wifiPSK || security == wifiSAE || security == wifiWEP
}

func wifiText(value string) *gtk.Label {
	label := menuLabel(value, "wifi-muted")
	label.SetLineWrap(true)
	label.SetMaxWidthChars(58)
	return label
}

func wifiIcon(name, class string, size int) *gtk.Image {
	image, _ := gtk.ImageNewFromIconName(name, gtk.ICON_SIZE_MENU)
	image.SetPixelSize(size)
	menuClass(image, class)
	return image
}

func wifiNetworkRow(point setupAccessPoint) *gtk.ListBoxRow {
	row, _ := gtk.ListBoxRowNew()
	box, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 12)
	menuClass(box, "wifi-network")
	strength, signal, bars := "Schwaches Signal", "weak", 1
	switch {
	case point.signal >= 80:
		strength, signal, bars = "Starkes Signal", "excellent", 4
	case point.signal >= 60:
		strength, signal, bars = "Gutes Signal", "good", 3
	case point.signal >= 35:
		strength, signal, bars = "Mittleres Signal", "ok", 2
	}
	// The themed icon follows the system; the bar glyph and label also work without it.
	box.PackStart(wifiIcon("network-wireless-signal-"+signal+"-symbolic", "wifi-net-icon", 19), false, false, 0)
	labels, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 2)
	name := menuLabel(point.ssid, "wifi-network-name")
	name.SetEllipsize(pango.ELLIPSIZE_END)
	name.SetMaxWidthChars(34)
	labels.PackStart(name, false, false, 0)
	protection := point.security
	if protection == "" || protection == "--" {
		protection = "Offen"
	}
	labels.PackStart(wifiText(protection+" · "+strength), false, false, 0)
	box.PackStart(labels, true, true, 0)
	if protection != "Offen" {
		box.PackStart(wifiIcon("changes-prevent-symbolic", "wifi-lock", 16), false, false, 0)
	}
	level := menuLabel([]string{"▂", "▂▄", "▂▄▆", "▂▄▆█"}[bars-1], "wifi-signal")
	level.SetTooltipText(fmt.Sprintf("Signal: %d %%", point.signal))
	box.PackEnd(level, false, false, 0)
	row.Add(box)
	return row
}

func wifiPageCSS(accent string) string {
	if !regexp.MustCompile(`^#[0-9a-fA-F]{6}$`).MatchString(accent) {
		accent = "#7154bb"
	}
	return fmt.Sprintf("@define-color wifi_accent %s;\n", accent) + wifiSettingsCSS
}

const wifiSettingsCSS = `
.wifi-settings { background: #f7f8fc; color: #242536; }
.wifi-settings.wifi-dark { background: #171923; color: #f4f2fa; }
.wifi-settings .wifi-body { padding: 22px 26px 26px; }
.wifi-settings .wifi-page-title { font-size: 24px; font-weight: 800; }
.wifi-settings .wifi-hero { padding: 15px 16px; border-radius: 15px; border: 1px solid alpha(@wifi_accent,.24); background: alpha(@wifi_accent,.13); }
.wifi-settings .wifi-hero-icon, .wifi-settings .wifi-net-icon { color: shade(@wifi_accent,.77); background: alpha(@wifi_accent,.12); padding: 8px; border-radius: 10px; }
.wifi-settings.wifi-dark .wifi-hero-icon, .wifi-settings.wifi-dark .wifi-net-icon { color: mix(@wifi_accent,#fff,.48); }
.wifi-settings .wifi-hero-title { font-size: 22px; font-weight: 800; }
.wifi-settings .wifi-heading, .wifi-settings .wifi-network-name { font-size: 15px; font-weight: 700; }
.wifi-settings .wifi-muted { color: #53556a; }
.wifi-settings.wifi-dark .wifi-muted { color: #c4c6d6; }
.wifi-settings .wifi-list { background: transparent; }
.wifi-settings .wifi-list row { margin: 0 0 5px; padding: 0; border-radius: 10px; border: 1px solid #e3e3ed; color: #242536; background: #fff; }
.wifi-settings.wifi-dark .wifi-list row { border-color: #3a3b4a; color: #f4f2fa; background: #222531; }
.wifi-settings .wifi-list row:hover { background: alpha(@wifi_accent,.10); }
.wifi-settings .wifi-list row:selected { border-color: @wifi_accent; background: alpha(@wifi_accent,.19); color: inherit; }
.wifi-settings .wifi-network { padding: 7px 10px; }
.wifi-settings .wifi-signal { color: shade(@wifi_accent,.78); min-width: 38px; }
.wifi-settings.wifi-dark .wifi-signal { color: mix(@wifi_accent,#fff,.45); }
.wifi-settings .wifi-lock { opacity: .76; }
.wifi-settings .wifi-status { min-height: 20px; }
.wifi-settings entry { min-height: 34px; border-radius: 8px; }
.wifi-settings .wifi-link, .wifi-settings .wifi-secondary, .wifi-settings .wifi-connect { background-image: none; box-shadow: none; text-shadow: none; border-radius: 9px; padding: 8px 13px; }
.wifi-settings .wifi-link { font-weight: 700; color: shade(@wifi_accent,.66); background: transparent; border-color: transparent; }
.wifi-settings .wifi-link:hover, .wifi-settings .wifi-link:checked { background: alpha(@wifi_accent,.13); }
.wifi-settings.wifi-dark .wifi-link { color: mix(@wifi_accent,#fff,.52); }
.wifi-settings .wifi-secondary { background: #fff; border: 1px solid #dedbe9; font-weight: 700; color: #242536; }
.wifi-settings.wifi-dark .wifi-secondary { background: #222531; border-color: #3a3b4a; color: #f4f2fa; }
.wifi-settings .wifi-secondary:hover { background: alpha(@wifi_accent,.14); }
.wifi-settings .wifi-connect { color: #fff; background: shade(@wifi_accent,.62); font-weight: 800; border: 1px solid shade(@wifi_accent,.62); padding-left: 20px; padding-right: 20px; }
.wifi-settings .wifi-connect:hover { background: shade(@wifi_accent,.72); }
.wifi-settings button:focus, .wifi-settings row:focus { outline-color: @wifi_accent; }
.wifi-settings button:disabled { opacity: .56; }

`
