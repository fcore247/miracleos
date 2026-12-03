package main

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestScannedWiFiSecurity(t *testing.T) {
	tests := map[string]string{
		"--": wifiOpen, "WPA1 WPA2": wifiPSK, "WPA2 WPA3": wifiPSK,
		"WPA3": wifiSAE, "OWE": wifiOWE, "WEP": wifiWEP,
	}
	for scanned, want := range tests {
		if got, err := scannedWiFiSecurity(scanned); got != want || err != nil {
			t.Errorf("%q: got %q with error %v, want %q", scanned, got, err, want)
		}
	}
	for _, unsupported := range []string{"WPA2 802.1X", "Unknown"} {
		if _, err := scannedWiFiSecurity(unsupported); !errors.Is(err, errWiFiUnsupported) {
			t.Errorf("%q: expected unsupported error, got %v", unsupported, err)
		}
	}
}

func TestMakeWiFiProfile(t *testing.T) {
	request := wifiConnectRequest{ssid: "A:B \\ Grüße", security: wifiSAE, password: "pass word: \\!", hidden: true}
	profile, err := makeWiFiProfile(request)
	if err != nil {
		t.Fatal(err)
	}
	wireless := profile["802-11-wireless"]
	if !reflect.DeepEqual(wireless["ssid"].Value(), []byte(request.ssid)) || wireless["hidden"].Value() != true {
		t.Fatal("SSID or hidden setting changed")
	}
	if profile["802-11-wireless-security"]["key-mgmt"].Value() != wifiSAE || profile["802-11-wireless-security"]["psk"].Value() != request.password {
		t.Fatal("security method or password changed")
	}
	if dbus.SignatureOf(profile).String() != "a{sa{sv}}" {
		t.Fatalf("unexpected NetworkManager profile signature: %s", dbus.SignatureOf(profile))
	}

	opened, err := makeWiFiProfile(wifiConnectRequest{ssid: "Drahtlos", security: wifiOpen, hidden: true})
	if err != nil || opened["802-11-wireless-security"] != nil {
		t.Fatal("open profile must not have a security setting")
	}
	for _, tc := range []struct {
		ssid, security, password string
		want                     error
	}{
		{"", wifiOpen, "", errWiFiSSID},
		{strings.Repeat("ü", 17), wifiOpen, "", errWiFiSSID},
		{"a\x00b", wifiOpen, "", errWiFiSSID},
		{"WLAN", wifiPSK, "", errWiFiSecret},
		{"WLAN", wifiPSK, "a\x00b", errWiFiSecret},
		{"WLAN", wifiOpen, "should not be silently ignored", errWiFiSecret},
	} {
		if _, err := makeWiFiProfile(wifiConnectRequest{ssid: tc.ssid, security: tc.security, password: tc.password}); !errors.Is(err, tc.want) {
			t.Errorf("SSID %q / %s: got %v, want %v", tc.ssid, tc.security, err, tc.want)
		}
	}
}

func TestPrivateLiveWiFiProfile(t *testing.T) {
	for _, security := range []string{wifiOpen, wifiPSK} {
		request := wifiConnectRequest{ssid: "Test", security: security, owner: "miracle"}
		if wifiNeedsPassword(security) {
			request.password = "example-test-only"
		}
		profile, err := makeWiFiProfile(request)
		if err != nil || !reflect.DeepEqual(profile["connection"]["permissions"].Value(), []string{"user:miracle:"}) {
			t.Fatalf("expected a profile private to the live user, error: %v", err)
		}
	}
	if err := classifyWiFiPermission(dbus.Error{Name: nmService + ".PermissionDenied"}); !errors.Is(err, errWiFiPermission) {
		t.Fatalf("permission denial should get a password-free explanation, got %v", err)
	}
}

func TestWiFiActivationOnTestBus(t *testing.T) {
	if os.Getenv("MIRACLEOS_TEST_WIFI_DBUS") != "1" {
		t.Skip("run with MIRACLEOS_TEST_WIFI_DBUS=1 under a dedicated dbus-run-session")
	}
	var busOptions []dbus.ConnOption
	if os.Getenv("MIRACLEOS_TEST_WIFI_DBUS_ANONYMOUS") == "1" {
		// Some test sandboxes prohibit even private Unix sockets. A dedicated
		// anonymous loopback bus must only ever receive the dummy data below.
		busOptions = append(busOptions, dbus.WithAuth(dbus.AuthAnonymous()))
	}
	server, err := dbus.ConnectSessionBus(busOptions...)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	reply, err := server.RequestName(nmService, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("couldn't reserve mock NetworkManager name: %v, %v", reply, err)
	}
	client, err := dbus.ConnectSessionBus(busOptions...)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, scenario := range []struct {
		name           string
		hidden, failed bool
	}{
		{"hidden connection saved after activation", true, false},
		{"selected visible BSSID is sent to NetworkManager", false, false},
		{"failed connection is not saved", true, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const root dbus.ObjectPath = "/org/freedesktop/NetworkManager"
			const device dbus.ObjectPath = root + "/Devices/1"
			const active dbus.ObjectPath = root + "/ActiveConnection/1"
			const saved dbus.ObjectPath = root + "/Settings/1"
			const selected dbus.ObjectPath = root + "/AccessPoint/1"
			const bssid = "AA:BB:CC:DD:EE:FF"
			wantAP := selected
			if scenario.hidden {
				wantAP = "/"
			}
			saves, cleanups := make(chan bool, 1), make(chan bool, 1)
			profiles := make(chan nmSettings, 1)
			err := server.ExportMethodTable(map[string]interface{}{
				"GetDeviceByIpIface": func(name string) (dbus.ObjectPath, *dbus.Error) {
					if name != "wlan0" {
						return "", dbus.MakeFailedError(errors.New("unexpected interface"))
					}
					return device, nil
				},
				"AddAndActivateConnection2": func(config nmSettings, dev, ap dbus.ObjectPath, options map[string]dbus.Variant) (dbus.ObjectPath, dbus.ObjectPath, map[string]dbus.Variant, *dbus.Error) {
					if dev != device || ap != wantAP || options["persist"].Value() != "volatile" {
						return "", "", nil, dbus.MakeFailedError(errors.New("unexpected activation parameters"))
					}
					profiles <- config
					return saved, active, map[string]dbus.Variant{}, nil
				},
				"DeactivateConnection": func(path dbus.ObjectPath) *dbus.Error {
					cleanups <- path == active
					return nil
				},
			}, root, nmService)
			if err != nil {
				t.Fatal(err)
			}
			err = server.ExportMethodTable(map[string]interface{}{
				"GetAllAccessPoints": func() ([]dbus.ObjectPath, *dbus.Error) { return []dbus.ObjectPath{selected}, nil },
			}, device, nmService+".Device.Wireless")
			if err != nil {
				t.Fatal(err)
			}
			err = server.ExportMethodTable(map[string]interface{}{
				"Get": func(iface, property string) (dbus.Variant, *dbus.Error) {
					if iface != nmService+".AccessPoint" || property != "HwAddress" {
						return dbus.MakeVariant("bad request"), dbus.MakeFailedError(errors.New("unexpected property"))
					}
					return dbus.MakeVariant(bssid), nil
				},
			}, selected, "org.freedesktop.DBus.Properties")
			if err != nil {
				t.Fatal(err)
			}
			err = server.ExportMethodTable(map[string]interface{}{
				"Save": func() *dbus.Error { saves <- true; return nil },
			}, saved, nmService+".Settings.Connection")
			if err != nil {
				t.Fatal(err)
			}
			err = server.ExportMethodTable(map[string]interface{}{
				"Get": func(iface, property string) (dbus.Variant, *dbus.Error) {
					if iface != nmService+".Connection.Active" || property != "State" {
						return dbus.MakeVariant("bad request"), dbus.MakeFailedError(errors.New("unexpected property"))
					}
					if scenario.failed {
						return dbus.MakeVariant(uint32(4)), nil
					}
					return dbus.MakeVariant(uint32(2)), nil
				},
			}, active, "org.freedesktop.DBus.Properties")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req := wifiConnectRequest{ssid: "Test", device: "wlan0", hidden: scenario.hidden, bssid: strings.ToLower(bssid), security: wifiPSK, password: "test secret"}
			profile, err := makeWiFiProfile(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := activateWiFiProfile(ctx, client, req, profile); (err != nil) != scenario.failed {
				t.Fatalf("unexpected activation error: %v", err)
			}
			select {
			case received := <-profiles:
				if received["802-11-wireless-security"]["psk"].Value() != req.password {
					t.Fatal("NetworkManager did not receive the password")
				}
			default:
				t.Fatal("NetworkManager did not receive the profile")
			}
			if (len(saves) > 0) == scenario.failed || (len(cleanups) > 0) != scenario.failed {
				t.Fatalf("wrong save or cleanup behavior: %d saves, %d cleanups", len(saves), len(cleanups))
			}
		})
	}
}
