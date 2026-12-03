package main

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	blue "github.com/MiracleOS-Team/desktop/internal/bluetooth"
	"github.com/godbus/dbus/v5"
	"github.com/gotk3/gotk3/gtk"
)

type fakeBluetoothBus struct {
	powered bool
	devices []blue.Device
	closed  chan struct{}
}

func (f *fakeBluetoothBus) Close() error { close(f.closed); return nil }
func (f *fakeBluetoothBus) Snapshot(context.Context) (blue.Snapshot, error) {
	return blue.Snapshot{Adapter: "/org/bluez/hci0", Powered: f.powered, Devices: append([]blue.Device(nil), f.devices...)}, nil
}
func (f *fakeBluetoothBus) Power(_ context.Context, _ dbus.ObjectPath, on bool) error {
	f.powered = on
	return nil
}
func (f *fakeBluetoothBus) StartScan(context.Context, dbus.ObjectPath) error {
	f.devices = []blue.Device{{Path: "/org/bluez/hci0/dev_TEST", Name: "Kopfhörer (Demo)", Address: "01:02:03:04:05:06", Icon: "audio-headphones"}}
	return nil
}
func (f *fakeBluetoothBus) StopScan(context.Context) error { return nil }
func (f *fakeBluetoothBus) Connect(context.Context, blue.Device) error {
	f.devices[0].Connected = true
	return nil
}
func (f *fakeBluetoothBus) Disconnect(context.Context, blue.Device) error {
	f.devices[0].Connected = false
	return nil
}
func (f *fakeBluetoothBus) Forget(context.Context, dbus.ObjectPath, blue.Device) error {
	f.devices = nil
	return nil
}
func (f *fakeBluetoothBus) Pair(context.Context, blue.Device, blue.PromptHandler) error {
	f.devices[0].Paired = true
	f.devices[0].Connected = true
	return nil
}

func TestSettingsBluetoothNavigation(t *testing.T) {
	if os.Getenv("MIRACLEOS_TEST_BLUETOOTH_PAGE") != "1" {
		t.Skip("run under a test display")
	}
	// GTK/WebKit records its initial OS thread. Run this GUI fixture in a
	// fresh process so it can also run alongside the Wi-Fi GUI fixture.
	if os.Getenv("MIRACLEOS_BLUETOOTH_TEST_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSettingsBluetoothNavigation$", "-test.v")
		cmd.Env = append(os.Environ(), "MIRACLEOS_BLUETOOTH_TEST_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	gtk.Init(nil)
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	provider, err := gtk.CssProviderNew()
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.LoadFromData(wifiPageCSS("#bf69a4") + bluetoothCSS); err != nil {
		t.Fatal(err)
	}
	web := newSettingsWindow()
	f := &fakeBluetoothBus{closed: make(chan struct{})}
	web.openBluetooth = func() (bluetoothBus, error) { return f, nil }
	defer web.ui.win.Destroy()
	wait := func(step string, navigate string, condition func() bool) {
		t.Helper()
		for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
			if navigate != "" {
				web.evaluate(navigate)
			}
			for gtk.EventsPending() {
				gtk.MainIterationDo(false)
			}
			if condition() {
				return
			}
			time.Sleep(45 * time.Millisecond)
		}
		t.Fatalf("Bluetooth: %s did not complete", step)
	}
	wait("navigate", "if (typeof navigate === 'function' && started && page !== 'Bluetooth') navigate('Bluetooth')", func() bool {
		return web.bluetooth != nil && web.bluetooth.GetMapped() && web.bluetooth.power.GetSensitive()
	})
	initial := web.bluetooth
	if initial.scan.GetSensitive() {
		t.Fatal("scan must be disabled until adapter is on")
	}
	initial.power.Clicked()
	wait("power", "", func() bool { return initial.scan.GetSensitive() })
	initial.scan.Clicked()
	wait("scan", "", func() bool { return initial.devices.GetRowAtIndex(0) != nil && initial.devices.GetSensitive() })
	initial.devices.SelectRow(initial.devices.GetRowAtIndex(0))
	if label, _ := initial.action.GetLabel(); !strings.HasPrefix(label, "Koppeln") {
		t.Fatalf("expected pair action, got %q", label)
	}
	initial.action.Clicked()
	wait("pair", "", func() bool {
		text, _ := initial.status.GetText()
		return text == "Gerät gekoppelt und verbunden."
	})
	if output := os.Getenv("MIRACLEOS_TEST_BLUETOOTH_SCREENSHOT"); output != "" {
		for end := time.Now().Add(600 * time.Millisecond); time.Now().Before(end); {
			for gtk.EventsPending() {
				gtk.MainIterationDo(false)
			}
			time.Sleep(15 * time.Millisecond)
		}
		win, err := web.ui.win.GetWindow()
		if err != nil {
			t.Fatal(err)
		}
		w, h := web.ui.win.GetSize()
		pix, err := win.PixbufGetFromWindow(0, 0, w, h)
		if err != nil {
			t.Fatal(err)
		}
		if err := pix.SavePNG(output, 6); err != nil {
			t.Fatal(err)
		}
	}
	initial.action.Clicked()
	wait("disconnect", "", func() bool {
		text, _ := initial.status.GetText()
		return text == "Gerät getrennt."
	})
	wait("leave", "if (typeof navigate === 'function' && page === 'Bluetooth') navigate('Übersicht')", func() bool {
		return web.bluetooth == nil
	})
	select {
	case <-f.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("page did not release its Bluetooth connection")
	}
}
