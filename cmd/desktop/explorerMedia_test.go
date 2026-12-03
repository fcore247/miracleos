package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MiracleOS-Team/desktop/internal/explorermedia"
	"github.com/godbus/dbus/v5"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

func waitForExplorerMedia(t *testing.T, message string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		for gtk.EventsPending() {
			gtk.MainIterationDo(false)
		}
		if ready() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(message)
}

func findExplorerButton(widget gtk.IWidget, label string) *gtk.Button {
	if button, ok := widget.(*gtk.Button); ok {
		text, _ := button.GetLabel()
		if text == label {
			return button
		}
	}
	var found *gtk.Button
	if container, ok := widget.(interface{ GetChildren() *glib.List }); ok {
		container.GetChildren().Foreach(func(item interface{}) {
			if found != nil {
				return
			}
			if raw, ok := item.(*gtk.Widget); ok {
				if child, err := raw.Cast(); err == nil {
					found = findExplorerButton(child, label)
				}
			}
		})
	}
	return found
}

func TestExplorerAudioCDWorkflow(t *testing.T) {
	if os.Getenv("MIRACLEOS_EXPLORER_MEDIA_TEST") != "1" {
		t.Skip("run with a private dbus-run-session and xvfb-run")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	address := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if address == "" {
		t.Fatal("private session bus missing")
	}
	var options []dbus.ConnOption
	if strings.HasPrefix(address, "nonce-tcp:") {
		// In test sandboxes with no Unix sockets, D-Bus verifies a private
		// nonce file before this test-only authentication mode is used.
		options = append(options, dbus.WithAuth(dbus.AuthAnonymous()))
	}
	bus, err := dbus.Connect(address, options...)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	client, err := dbus.Connect(address, options...)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const udisks = "org.freedesktop.UDisks2"
	const root = "/org/freedesktop/UDisks2"
	if response, err := bus.RequestName(udisks, dbus.NameFlagDoNotQueue); err != nil || response != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("could not register simulated media broker: %v, %v", response, err)
	}

	sandbox := t.TempDir()
	t.Setenv("HOME", sandbox)
	t.Setenv("TMPDIR", sandbox)
	t.Setenv("PATH", sandbox+":"+os.Getenv("PATH"))
	t.Setenv("CLIPBOARD_TEST_FILE", filepath.Join(sandbox, "clipboard.txt"))
	gate := filepath.Join(sandbox, "export-progress")
	t.Setenv("CD_TEST_PROGRESS", gate)
	for cmd, script := range map[string]string{
		"cdparanoia": `#!/bin/sh
set -eu
[ "$2" = "/dev/sr99" ]
if [ "$3" = "-Q" ]; then
	printf '  1.  750 [00:10.00] 0 [00:00.00] no no 2\n  4.  900 [00:12.00] 750 [00:10.00] no no 2\n' >&2
else
	i=0
	while [ ! -f "$CD_TEST_PROGRESS.$7" ] && [ "$i" -lt 100 ]; do i=$((i + 1)); sleep .05; done
	printf 'RIFFxxxxWAVE12345678901234567890123456789012345678901234567890' > "$8"
fi
`,
		"wl-copy":  "#!/bin/sh\ncat > \"$CLIPBOARD_TEST_FILE\"\n",
		"wl-paste": "#!/bin/sh\ncat \"$CLIPBOARD_TEST_FILE\"\n",
	} {
		if err := os.WriteFile(filepath.Join(sandbox, cmd), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	usb := filepath.Join(sandbox, "USB Stick")
	if err := os.Mkdir(usb, 0o700); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(sandbox, "Data CD")
	if err := os.Mkdir(disk, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disk, "Readme.txt"), []byte("example"), 0o600); err != nil {
		t.Fatal(err)
	}
	objects := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}
	for device, optical := range map[string]bool{"sr98": true, "sr99": true, "sdz1": false} {
		drive := dbus.ObjectPath(root + "/drives/" + device)
		tracks := uint32(0)
		connection := "usb"
		if optical {
			connection = "sata"
		}
		if device == "sr99" {
			tracks = 2
		}
		objects[drive] = map[string]map[string]dbus.Variant{udisks + ".Drive": {
			"ConnectionBus": dbus.MakeVariant(connection), "Optical": dbus.MakeVariant(optical),
			"OpticalNumAudioTracks": dbus.MakeVariant(tracks), "TimeMediaDetected": dbus.MakeVariant(uint64(42)),
		}}
		block := dbus.ObjectPath(root + "/block_devices/" + device)
		objects[block] = map[string]map[string]dbus.Variant{udisks + ".Block": {
			"Drive": dbus.MakeVariant(drive), "Device": dbus.MakeVariant([]byte("/dev/" + device + "\x00")),
		}}
		if tracks == 0 {
			objects[block][udisks+".Filesystem"] = map[string]dbus.Variant{"MountPoints": dbus.MakeVariant([][]byte{})}
			err := bus.ExportMethodTable(map[string]any{
				"Mount": func(options map[string]dbus.Variant) (string, *dbus.Error) {
					if optical {
						if options["options"].Value() != "ro" {
							return "", dbus.MakeFailedError(os.ErrPermission)
						}
						return disk, nil
					}
					return usb, nil
				},
			}, block, udisks+".Filesystem")
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	err = bus.ExportMethodTable(map[string]any{
		"GetManagedObjects": func() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) { return objects, nil },
	}, root, "org.freedesktop.DBus.ObjectManager")
	if err != nil {
		t.Fatal(err)
	}

	if err := gtk.InitCheck(nil); err != nil {
		t.Fatal(err)
	}
	provider, err := gtk.CssProviderNew()
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.LoadFromData(explorerCDCSS); err != nil {
		t.Fatalf("CD theme does not parse: %v", err)
	}
	fm := newGlassFileManagerWithMedia(sandbox, nil, explorermedia.OnConnection(client))
	defer fm.window.Destroy()
	waitForExplorerMedia(t, "Audio CD and USB were not shown in the sidebar", func() bool {
		return fm.media.buttons["/dev/sr98"] != nil && fm.media.buttons["/dev/sr99"] != nil && fm.media.buttons["/dev/sdz1"] != nil
	})
	fm.media.buttons["/dev/sr98"].Clicked()
	waitForExplorerMedia(t, "data CD did not mount read-only or open in Explorer", func() bool {
		status, _ := fm.status.GetText()
		return fm.current == disk && strings.HasPrefix(status, "1 Elemente")
	})
	fm.media.buttons["/dev/sr99"].Clicked()
	waitForExplorerMedia(t, "Audio CD track was not rendered", func() bool {
		status, _ := fm.status.GetText()
		return status == "2 Titel auf der Audio-CD"
	})
	export := findExplorerButton(fm.view, "Alle Titel kopieren")
	if export == nil {
		t.Fatal("audio export button not present")
	}
	cd := fm.media.audio["/dev/sr99"]
	firstTrack := func() bool {
		title, _ := cd.view.current.GetText()
		count, _ := cd.view.count.GetText()
		row, _ := cd.view.rows[1].state.GetText()
		return title == "Titel 01 wird kopiert" && count == "1 von 2" && row == "Wird kopiert" && cd.view.bar.GetFraction() == 0
	}
	export.Clicked()
	waitForExplorerMedia(t, "first track and copy counter did not appear", firstTrack)
	cd.view.cancel.Clicked()
	waitForExplorerMedia(t, "cancel did not return to a retryable state", func() bool {
		return !cd.exporting && cd.result == "Kopieren abgebrochen." && cd.view.copy.GetSensitive() && len(fm.tabs) == 1
	})
	export.Clicked()
	waitForExplorerMedia(t, "retry did not return to the first track", firstTrack)
	if err := os.WriteFile(gate+".1", nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitForExplorerMedia(t, "second track, counter, and progress did not update", func() bool {
		title, _ := cd.view.current.GetText()
		count, _ := cd.view.count.GetText()
		done, _ := cd.view.rows[1].state.GetText()
		row, _ := cd.view.rows[4].state.GetText()
		return title == "Titel 04 wird kopiert" && count == "2 von 2" && done == "Fertig" && row == "Wird kopiert" && cd.view.bar.GetFraction() == .5
	})
	if err := os.WriteFile(gate+".4", nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitForExplorerMedia(t, "audio extraction did not open a new Explorer tab", func() bool {
		return len(fm.tabs) == 2 && strings.HasPrefix(filepath.Base(fm.current), "miracleos-audio-cd-")
	})
	if _, err := os.Stat(filepath.Join(fm.current, "Titel 04.wav")); err != nil {
		t.Fatalf("actual disc title number was not preserved: %v", err)
	}
	audio := filepath.Join(fm.current, "Titel 01.wav")
	fm.selection = []string{audio}
	fm.copySelection(false)
	waitForExplorerMedia(t, "Explorer did not copy the resulting WAV file to the clipboard", func() bool {
		status, _ := fm.status.GetText()
		return status == "1 Elemente kopiert."
	})
	fm.media.buttons["/dev/sdz1"].Clicked()
	waitForExplorerMedia(t, "USB volume did not open from the sidebar", func() bool {
		return fm.current == usb
	})
	fm.pasteInto(fm.current)
	waitForExplorerMedia(t, "Explorer did not paste the WAV file to the USB volume", func() bool {
		status, _ := fm.status.GetText()
		return status == "Dateien eingefügt."
	})
	data, err := os.ReadFile(filepath.Join(usb, "Titel 01.wav"))
	if err != nil || !strings.HasPrefix(string(data), "RIFF") {
		t.Fatalf("WAV not copied to the USB path: %v", err)
	}
}
