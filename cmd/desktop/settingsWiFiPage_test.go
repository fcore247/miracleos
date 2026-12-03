package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gtk"
)

func TestSettingsWiFiPageNavigation(t *testing.T) {
	if os.Getenv("MIRACLEOS_TEST_WIFI_PAGE") != "1" {
		t.Skip("run under a test display with MIRACLEOS_TEST_WIFI_PAGE=1")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	gtk.Init(nil)
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("PATH", tmp+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(tmp, "nmcli"), []byte(`#!/bin/sh
case "$*" in
  *DEVICE,TYPE*) echo 'wlan0:wifi' ;;
  *SIGNAL*) printf '%s\n' 'AA\:BB\:CC\:DD\:EE\:01:Testlabor:WPA2:94' 'AA\:BB\:CC\:DD\:EE\:02:Gast:--:62' ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	provider, err := gtk.CssProviderNew()
	if err != nil {
		t.Fatal(err)
	}
	if err = provider.LoadFromData(wifiPageCSS("#7154bb")); err != nil {
		t.Fatal(err)
	}
	web := newSettingsWindow()
	defer web.ui.win.Destroy()
	wait := func(script string, condition func() bool) {
		t.Helper()
		for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
			web.evaluate(script)
			for gtk.EventsPending() {
				gtk.MainIterationDo(false)
			}
			if condition() {
				return
			}
			time.Sleep(45 * time.Millisecond)
		}
		t.Fatal("settings navigation did not complete")
	}
	wait(`if (typeof navigate === "function" && started && page !== "Netzwerk") navigate("Netzwerk")`, func() bool {
		return web.wifi != nil && web.wifi.GetMapped() && web.wifi.networks.GetRowAtIndex(1) != nil
	})
	initial := web.wifi
	if !initial.secretBox.GetVisible() || initial.secret.GetVisibility() {
		t.Fatal("secured selected network must show a masked password field")
	}
	if output := os.Getenv("MIRACLEOS_TEST_WIFI_SCREENSHOT"); output != "" {
		for end := time.Now().Add(650 * time.Millisecond); time.Now().Before(end); {
			for gtk.EventsPending() {
				gtk.MainIterationDo(false)
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Logf("Wi-Fi pane allocation: %d px", initial.GetAllocatedWidth())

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
	initial.secret.SetText("dummy-secret")
	initial.networks.SelectRow(initial.networks.GetRowAtIndex(1))
	if initial.secretBox.GetVisible() || initial.secret.GetTextLength() != 0 {
		t.Fatal("open network must hide and clear the password")
	}
	initial.manualToggle.SetActive(true)
	if !initial.manualBox.GetVisible() || !initial.secretBox.GetVisible() {
		t.Fatal("hidden network must expose its name and security fields")
	}
	if title, _ := web.ui.win.GetTitle(); strings.Contains(title, "dummy-secret") {
		t.Fatal("the test secret must not appear in the window title")
	}
	wait(`if (typeof navigate === "function" && page === "Netzwerk") navigate("Übersicht")`, func() bool {
		return web.wifi == nil && !initial.GetMapped()
	})
	wait(`if (typeof navigate === "function" && page !== "Netzwerk") navigate("Netzwerk")`, func() bool {
		return web.wifi != nil && web.wifi != initial && web.wifi.GetMapped()
	})
}
