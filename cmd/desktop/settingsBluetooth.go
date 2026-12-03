package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"
	"unicode"

	blue "github.com/MiracleOS-Team/desktop/internal/bluetooth"
	"github.com/godbus/dbus/v5"
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

type settingsBluetoothPage struct {
	*gtk.ScrolledWindow
	devices                     *gtk.ListBox
	status                      *gtk.Label
	power, scan, action, forget *gtk.Button
}

type bluetoothJob struct {
	kind    string
	adapter dbus.ObjectPath
	target  blue.Device
}
type bluetoothState struct {
	snapshot blue.Snapshot
	err      error
	job      string
	scanning bool
}

type bluetoothBus interface {
	Close() error
	Snapshot(context.Context) (blue.Snapshot, error)
	Power(context.Context, dbus.ObjectPath, bool) error
	StartScan(context.Context, dbus.ObjectPath) error
	StopScan(context.Context) error
	Connect(context.Context, blue.Device) error
	Disconnect(context.Context, blue.Device) error
	Forget(context.Context, dbus.ObjectPath, blue.Device) error
	Pair(context.Context, blue.Device, blue.PromptHandler) error
}

type openBluetoothBus func() (bluetoothBus, error)

func systemBluetoothBus() (bluetoothBus, error) { return blue.Open() }

func newSettingsBluetoothPage(parent *gtk.Window, preferences systemPreferences, open openBluetoothBus) *settingsBluetoothPage {
	scroll, _ := gtk.ScrolledWindowNew(nil, nil)
	scroll.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	menuClass(scroll, "wifi-settings")
	menuClass(scroll, "bluetooth-settings")
	if preferences.Dark {
		menuClass(scroll, "wifi-dark")
	}
	if screen, err := gdk.ScreenGetDefault(); err == nil {
		if css, err := gtk.CssProviderNew(); err == nil && css.LoadFromData(wifiPageCSS(preferences.Accent)+bluetoothCSS) == nil {
			gtk.AddProviderForScreen(screen, css, gtk.STYLE_PROVIDER_PRIORITY_USER+2)
			scroll.Connect("destroy", func() { gtk.RemoveProviderForScreen(screen, css) })
		}
	}
	body, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 14)
	menuClass(body, "wifi-body")
	scroll.Add(body)
	body.PackStart(menuLabel("Bluetooth", "wifi-page-title"), false, false, 0)
	hero, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 16)
	menuClass(hero, "wifi-hero")
	hero.PackStart(bluetoothGlyph("ᛒ", "wifi-hero-icon"), false, false, 0)
	intro, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 4)
	intro.PackStart(menuLabel("Geräte verbinden", "wifi-hero-title"), false, false, 0)
	intro.PackStart(wifiText("Kopfhörer, Tastaturen und andere Geräte an einem Ort."), false, false, 0)
	hero.PackStart(intro, true, true, 0)
	body.PackStart(hero, false, false, 0)

	toolbar, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 8)
	toolbar.PackStart(menuLabel("Bluetooth-Geräte", "wifi-heading"), true, true, 0)
	body.PackStart(toolbar, false, false, 0)
	status := wifiText("Bluetooth-Adapter wird gesucht …")
	menuClass(status, "wifi-status")
	body.PackStart(status, false, false, 0)
	devices, _ := gtk.ListBoxNew()
	devices.SetSelectionMode(gtk.SELECTION_SINGLE)
	menuClass(devices, "wifi-list")
	body.PackStart(devices, false, false, 0)
	footer, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 8)
	body.PackStart(footer, false, false, 0)

	ctx, cancel := context.WithCancel(context.Background())
	alive, busy, scanning := true, true, false
	var previous blue.Snapshot
	var power, scan, forget, action *gtk.Button
	var pairingDialog *gtk.Dialog
	jobs := make(chan bluetoothJob, 1)
	scroll.Connect("destroy", func() {
		alive = false
		cancel()
		if pairingDialog != nil {
			pairingDialog.Response(gtk.RESPONSE_CANCEL)
		}
	})
	dispatch := func(job bluetoothJob, message string) {
		if busy || !alive {
			return
		}
		busy = true
		status.SetText(message)
		devices.SetSensitive(false)
		for _, b := range []*gtk.Button{power, scan, forget, action} {
			b.SetSensitive(false)
		}
		jobs <- job
	}
	selected := func() (blue.Device, bool) {
		row := devices.GetSelectedRow()
		if row == nil || row.GetIndex() < 0 || row.GetIndex() >= len(previous.Devices) {
			return blue.Device{}, false
		}
		return previous.Devices[row.GetIndex()], true
	}
	update := func() {
		d, ok := selected()
		available := previous.Adapter != ""
		power.SetSensitive(!busy && available)
		scan.SetSensitive(!busy && available && previous.Powered)
		forget.SetSensitive(!busy && ok && d.Paired)
		action.SetSensitive(!busy && ok && previous.Powered)
		devices.SetSensitive(!busy)
		if previous.Powered {
			power.SetLabel("Ausschalten")
		} else {
			power.SetLabel("Einschalten")
		}
		if scanning {
			scan.SetLabel("Suche stoppen")
		} else {
			scan.SetLabel("Geräte suchen")
		}
		switch {
		case d.Connected:
			action.SetLabel("Trennen")
		case d.Paired:
			action.SetLabel("Verbinden  →")
		default:
			action.SetLabel("Koppeln  →")
		}
	}
	power = settingsButton("Einschalten", func() {
		kind := "on"
		if previous.Powered {
			kind = "off"
		}
		dispatch(bluetoothJob{kind: kind, adapter: previous.Adapter}, "Bluetooth wird umgeschaltet …")
	})
	scan = settingsButton("Geräte suchen", func() {
		kind := "scan"
		if scanning {
			kind = "stop"
		}
		dispatch(bluetoothJob{kind: kind, adapter: previous.Adapter}, "Bluetooth-Suche wird aktualisiert …")
	})
	action = settingsButton("Koppeln  →", func() {
		d, ok := selected()
		if !ok {
			return
		}
		kind, message := "pair", "Kopplung läuft …"
		if d.Connected {
			kind, message = "disconnect", "Verbindung wird getrennt …"
		} else if d.Paired {
			kind, message = "connect", "Verbindung wird hergestellt …"
		}
		dispatch(bluetoothJob{kind: kind, adapter: previous.Adapter, target: d}, message)
	})
	forget = settingsButton("Gerät entfernen …", func() {
		d, ok := selected()
		if !ok || !d.Paired {
			return
		}
		dialog := gtk.MessageDialogNew(parent, gtk.DIALOG_MODAL|gtk.DIALOG_DESTROY_WITH_PARENT, gtk.MESSAGE_QUESTION, gtk.BUTTONS_NONE, "„%s“ entfernen?", bluetoothLabel(d.Name))
		_, _ = dialog.AddButton("Abbrechen", gtk.RESPONSE_CANCEL)
		_, _ = dialog.AddButton("Entfernen", gtk.RESPONSE_ACCEPT)
		response := dialog.Run()
		dialog.Destroy()
		if response == gtk.RESPONSE_ACCEPT {
			dispatch(bluetoothJob{kind: "forget", adapter: previous.Adapter, target: d}, "Kopplung wird entfernt …")
		}
	})
	menuClass(power, "wifi-secondary")
	menuClass(scan, "wifi-secondary")
	menuClass(forget, "wifi-link")
	menuClass(action, "wifi-connect")
	toolbar.PackEnd(scan, false, false, 0)
	toolbar.PackEnd(power, false, false, 0)
	footer.PackStart(forget, false, false, 0)
	footer.PackEnd(action, false, false, 0)
	devices.Connect("row-selected", update)
	body.ShowAll()
	update()

	prompt := func(wait context.Context, req blue.Prompt) (string, bool) {
		type answer struct {
			code   string
			accept bool
		}
		reply := make(chan answer, 1)
		glib.IdleAdd(func() {
			if !alive || wait.Err() != nil {
				reply <- answer{}
				return
			}
			name := bluetoothLabel(req.Device)
			if req.Kind == blue.ShowCode {
				status.SetText("Kopplung mit „" + name + "“: Gib dort " + bluetoothLabel(req.Code) + " ein.")
				reply <- answer{accept: true}
				return
			}
			dialog, _ := gtk.DialogNew()
			pairingDialog = dialog
			dialog.SetTitle("Bluetooth koppeln")
			dialog.SetTransientFor(parent)
			dialog.SetDestroyWithParent(true)
			dialog.SetModal(true)
			dialog.SetDefaultSize(350, 120)
			container, _ := dialog.GetContentArea()
			container.SetBorderWidth(16)
			container.SetSpacing(10)
			ask := "„" + name + "“ koppeln?"
			switch req.Kind {
			case blue.ConfirmCode:
				ask = "Wird auf „" + name + "“ ebenfalls " + req.Code + " angezeigt?"
			case blue.PIN:
				ask = "Gib die PIN für „" + name + "“ ein."
			case blue.Passkey:
				ask = "Gib den Kopplungscode für „" + name + "“ ein."
			}
			container.PackStart(wifiText(ask), false, false, 0)
			var entry *gtk.Entry
			if req.Kind == blue.PIN || req.Kind == blue.Passkey {
				entry, _ = gtk.EntryNew()
				if req.Kind == blue.Passkey {
					entry.SetInputPurpose(gtk.INPUT_PURPOSE_DIGITS)
					entry.SetMaxLength(6)
				} else {
					entry.SetMaxLength(16)
				}
				entry.SetPlaceholderText("Bluetooth-Kopplungscode")
				container.PackStart(entry, false, false, 0)
				entry.Connect("activate", func() { dialog.Response(gtk.RESPONSE_ACCEPT) })
			}
			_, _ = dialog.AddButton("Abbrechen", gtk.RESPONSE_CANCEL)
			_, _ = dialog.AddButton("Bestätigen", gtk.RESPONSE_ACCEPT)
			stopped := make(chan struct{})
			go func() {
				select {
				case <-wait.Done():
					glib.IdleAdd(func() {
						if pairingDialog == dialog {
							dialog.Response(gtk.RESPONSE_CANCEL)
						}
					})
				case <-stopped:
				}
			}()
			dialog.ShowAll()
			response := dialog.Run()
			close(stopped)
			var code string
			if entry != nil {
				code, _ = entry.GetText()
				entry.SetText("")
			}
			pairingDialog = nil
			dialog.Destroy()
			reply <- answer{code, response == gtk.RESPONSE_ACCEPT}
		})
		select {
		case result := <-reply:
			return result.code, result.accept
		case <-wait.Done():
			return "", false
		}
	}

	var initialized bool
	var message string
	notify := func(event bluetoothState) {
		glib.IdleAdd(func() {
			if !alive {
				return
			}
			if event.job != "" || !initialized {
				busy = false
			}
			initialized = true
			scanning = event.scanning
			if !reflect.DeepEqual(previous, event.snapshot) {
				d, _ := selected()
				previous = event.snapshot
				// Rebuild only when the adapter or rows changed, not on every poll.
				for row := devices.GetRowAtIndex(0); row != nil; row = devices.GetRowAtIndex(0) {
					row.Destroy()
				}
				preferred := -1
				for i, item := range previous.Devices {
					devices.Add(bluetoothDeviceRow(item))
					if item.Path == d.Path {
						preferred = i
					}
				}
				devices.ShowAll()
				if preferred >= 0 {
					devices.SelectRow(devices.GetRowAtIndex(preferred))
				}
			}
			if event.job != "" {
				message = bluetoothResult(event.job, event.err)
			}
			switch {
			case busy:
				// Preserve the pairing prompt or the action-in-progress message.
			case event.err != nil && event.job == "":
				status.SetText("Bluetooth ist momentan nicht verfügbar.")
			case previous.Adapter == "":
				status.SetText("Kein Bluetooth-Adapter erkannt. Nicht jedes Laptop-Modell hat Bluetooth.")
			case message != "":
				status.SetText(message)
			case !previous.Powered:
				status.SetText("Bluetooth ist ausgeschaltet.")
			case scanning:
				status.SetText("Suche läuft. Versetze dein Gerät in den Kopplungsmodus.")
			case len(previous.Devices) == 0:
				status.SetText("Noch keine Geräte. Starte die Suche.")
			default:
				status.SetText("Wähle ein Gerät aus, um es zu koppeln oder zu verbinden.")
			}
			update()
		})
	}
	go runBluetoothPage(ctx, jobs, prompt, notify, open)
	return &settingsBluetoothPage{scroll, devices, status, power, scan, action, forget}
}

func runBluetoothPage(ctx context.Context, jobs <-chan bluetoothJob, prompt blue.PromptHandler, notify func(bluetoothState), open openBluetoothBus) {
	var client bluetoothBus
	defer func() {
		if client != nil {
			_ = client.Close()
		}
	}()
	var scanningUntil time.Time
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	poll := func(job bluetoothJob) {
		if client == nil {
			c, err := open()
			if err != nil {
				notify(bluetoothState{err: err, job: job.kind})
				return
			}
			client = c
		}
		short, closeShort := context.WithTimeout(ctx, 4*time.Second)
		defer closeShort()
		var err error
		if !scanningUntil.IsZero() && (time.Now().After(scanningUntil) || job.kind == "stop" || job.kind == "pair" || job.kind == "off") {
			err = client.StopScan(short)
			scanningUntil = time.Time{}
		}
		switch job.kind {
		case "scan":
			if err = client.StartScan(short, job.adapter); err == nil {
				scanningUntil = time.Now().Add(16 * time.Second)
			}
		case "on", "off":
			err = client.Power(short, job.adapter, job.kind == "on")
		case "connect", "disconnect", "pair":
			request, done := context.WithTimeout(ctx, 65*time.Second)
			switch job.kind {
			case "connect":
				err = client.Connect(request, job.target)
			case "disconnect":
				err = client.Disconnect(request, job.target)
			case "pair":
				err = client.Pair(request, job.target, prompt)
			}
			done()
		case "forget":
			err = client.Forget(short, job.adapter, job.target)
		}
		// Pairing may have spent over a minute waiting for the user's code.
		read, closeRead := context.WithTimeout(ctx, 4*time.Second)
		defer closeRead()
		snapshot, snapshotErr := client.Snapshot(read)
		if err == nil {
			err = snapshotErr
		}
		if snapshot.Adapter == "" || !snapshot.Powered {
			scanningUntil = time.Time{}
		}
		if ctx.Err() == nil {
			notify(bluetoothState{snapshot, err, job.kind, !scanningUntil.IsZero()})
		}
	}
	poll(bluetoothJob{})
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll(bluetoothJob{})
		case job := <-jobs:
			poll(job)
		}
	}
}

func bluetoothResult(job string, err error) string {
	switch {
	case errors.Is(err, blue.ErrCanceled):
		return "Kopplung abgebrochen."
	case errors.Is(err, blue.ErrConnectAfterPair):
		return "Gekoppelt. Zum Verbinden wähle das Gerät und versuche es erneut."
	case blue.ErrorName(err) == "org.bluez.Error.AuthenticationRejected":
		return "Kopplung nicht bestätigt."
	case blue.ErrorName(err) == "org.bluez.Error.AuthenticationFailed":
		return "Kopplung fehlgeschlagen. Prüfe den Code und versetze das Gerät erneut in den Kopplungsmodus."
	case blue.ErrorName(err) == "org.bluez.Error.Blocked":
		return "Bluetooth ist blockiert. Prüfe den Flugmodus oder den Funkschalter am Laptop."
	case err != nil:
		return "Die Bluetooth-Aktion ist fehlgeschlagen. Prüfe, ob das Gerät in der Nähe und bereit ist."
	}
	switch job {
	case "pair":
		return "Gerät gekoppelt und verbunden."
	case "connect":
		return "Gerät verbunden."
	case "disconnect":
		return "Gerät getrennt."
	case "forget":
		return "Gerät entfernt."
	}
	return ""
}

func bluetoothLabel(text string) string {
	runes := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text))
	if len(runes) > 64 {
		return string(runes[:61]) + "…"
	}
	return string(runes)
}

func bluetoothDeviceRow(device blue.Device) *gtk.ListBoxRow {
	row, _ := gtk.ListBoxRowNew()
	box, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 12)
	menuClass(box, "wifi-network")
	glyph := "ᛒ"
	switch device.Icon {
	case "audio-headphones", "audio-headset":
		glyph = "♫"
	case "input-keyboard":
		glyph = "⌨"
	case "input-mouse":
		glyph = "◉"
	case "phone", "computer":
		glyph = "▣"
	}
	box.PackStart(bluetoothGlyph(glyph, "wifi-net-icon"), false, false, 0)
	labels, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 2)
	label := menuLabel(bluetoothLabel(device.Name), "wifi-network-name")
	label.SetLineWrap(true)
	label.SetMaxWidthChars(34)
	labels.PackStart(label, false, false, 0)
	labels.PackStart(wifiText(bluetoothLabel(device.Address)), false, false, 0)
	box.PackStart(labels, true, true, 0)
	state := "Nicht gekoppelt"
	if device.Connected {
		state = "Verbunden"
	} else if device.Paired {
		state = "Gekoppelt"
	}
	badge := menuLabel(state, "bluetooth-badge")
	box.PackEnd(badge, false, false, 0)
	row.Add(box)
	return row
}

func bluetoothGlyph(symbol, class string) *gtk.Label {
	label := menuLabel(symbol, class)
	label.SetXAlign(.5)
	menuClass(label, "bluetooth-glyph")
	return label
}

const bluetoothCSS = `
.bluetooth-settings .bluetooth-glyph { font-size: 19px; font-weight: 700; min-width: 20px; }
.bluetooth-settings .bluetooth-glyph.wifi-hero-icon { font-size: 27px; min-width: 32px; }
.bluetooth-settings .bluetooth-badge { border-radius: 12px; padding: 4px 9px; color: shade(@wifi_accent,.66); background: alpha(@wifi_accent,.13); font-weight: 700; }
.bluetooth-settings.wifi-dark .bluetooth-badge { color: mix(@wifi_accent,#fff,.54); }
`
