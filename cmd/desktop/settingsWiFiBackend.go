package main

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const nmService = "org.freedesktop.NetworkManager"

const (
	wifiOpen = "open"
	wifiPSK  = "wpa-psk"
	wifiSAE  = "sae"
	wifiOWE  = "owe"
	wifiWEP  = "none"
)

var (
	errWiFiUnsupported = errors.New("Dieses WLAN benötigt zusätzliche Einstellungen. Verwende dafür die erweiterten Netzwerkprofile.")
	errWiFiSSID        = errors.New("Gib einen WLAN-Namen mit 1–32 Bytes ein.")
	errWiFiSecret      = errors.New("Gib ein gültiges WLAN-Passwort ein.")
	errWiFiPermission  = errors.New("Der Netzwerkdienst erlaubt dieser Sitzung keine WLAN-Verbindung. Ein Root-Passwort ist dafür nicht vorgesehen.")
	errWiFiSave        = errors.New("Verbunden, aber das WLAN-Profil konnte nicht gespeichert werden.")
)

type wifiConnectRequest struct {
	device, ssid, bssid, security, password string
	hidden                                  bool
	owner                                   string
}

type nmSettings map[string]map[string]dbus.Variant

func splitNMFields(line string) []string {
	fields := []string{}
	var value strings.Builder
	escaped := false
	for _, r := range line {
		if escaped {
			value.WriteRune(r)
			escaped = false
		} else if r == '\\' {
			escaped = true
		} else if r == ':' {
			fields = append(fields, value.String())
			value.Reset()
		} else {
			value.WriteRune(r)
		}
	}
	if escaped {
		value.WriteRune('\\')
	}
	return append(fields, value.String())
}

func setupWiFiDevice(output string) string {
	for _, line := range strings.Split(output, "\n") {
		fields := splitNMFields(line)
		if len(fields) == 2 && fields[1] == "wifi" {
			return fields[0]
		}
	}
	return ""
}

type setupAccessPoint struct {
	bssid, ssid, security string
	signal                int
}

func setupAccessPoints(output string) []setupAccessPoint {
	points := []setupAccessPoint{}
	seen := map[[2]string]int{}
	for _, line := range strings.Split(output, "\n") {
		f := splitNMFields(line)
		if len(f) != 4 || f[1] == "" {
			continue
		}
		if _, err := net.ParseMAC(f[0]); err != nil {
			continue
		}
		strength, _ := strconv.Atoi(f[3])
		point := setupAccessPoint{f[0], f[1], f[2], strength}
		key := [2]string{f[1], f[2]}
		if index, ok := seen[key]; ok {
			if strength > points[index].signal {
				points[index] = point
			}
			continue
		}
		seen[key] = len(points)
		points = append(points, point)
	}
	return points
}

func scannedWiFiSecurity(security string) (string, error) {
	fields := strings.Fields(strings.ToUpper(security))
	has := func(key string) bool {
		for _, field := range fields {
			if field == key {
				return true
			}
		}
		return false
	}
	switch {
	case has("802.1X"):
		return "", errWiFiUnsupported
	case has("WPA1") || has("WPA2"):
		return wifiPSK, nil
	case has("WPA3"):
		return wifiSAE, nil
	case has("OWE") || has("OWE-TM"):
		return wifiOWE, nil
	case has("WEP"):
		return wifiWEP, nil
	case len(fields) == 0 || (len(fields) == 1 && fields[0] == "--"):
		return wifiOpen, nil
	default:
		return "", errWiFiUnsupported
	}
}

func makeWiFiProfile(request wifiConnectRequest) (nmSettings, error) {
	if len(request.ssid) == 0 || len(request.ssid) > 32 || strings.ContainsAny(request.ssid, "\x00\r\n") {
		return nil, errWiFiSSID
	}
	if strings.ContainsAny(request.password, "\x00\r\n") {
		return nil, errWiFiSecret
	}
	profile := nmSettings{
		"connection": {
			"id":   dbus.MakeVariant(request.ssid),
			"type": dbus.MakeVariant("802-11-wireless"),
		},
		"802-11-wireless": {
			"ssid":   dbus.MakeVariant([]byte(request.ssid)),
			"mode":   dbus.MakeVariant("infrastructure"),
			"hidden": dbus.MakeVariant(request.hidden),
		},
		"ipv4": {"method": dbus.MakeVariant("auto")},
		"ipv6": {"method": dbus.MakeVariant("auto")},
	}
	if request.owner != "" {
		profile["connection"]["permissions"] = dbus.MakeVariant([]string{"user:" + request.owner + ":"})
	}
	switch request.security {
	case wifiOpen:
		if request.password != "" {
			return nil, errWiFiSecret
		}
		return profile, nil
	case wifiPSK, wifiSAE, wifiWEP:
		if request.password == "" {
			return nil, errWiFiSecret
		}
	case wifiOWE:
		if request.password != "" {
			return nil, errWiFiSecret
		}
	default:
		return nil, errWiFiUnsupported
	}
	security := map[string]dbus.Variant{"key-mgmt": dbus.MakeVariant(request.security)}
	switch request.security {
	case wifiPSK, wifiSAE:
		security["psk"] = dbus.MakeVariant(request.password)
	case wifiWEP:
		security["wep-key0"] = dbus.MakeVariant(request.password)
		security["wep-key-type"] = dbus.MakeVariant(uint32(1))
	}
	profile["802-11-wireless-security"] = security
	return profile, nil
}

func nmProperty(ctx context.Context, object dbus.BusObject, iface, name string) (dbus.Variant, error) {
	var value dbus.Variant
	err := object.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, iface, name).Store(&value)
	return value, err
}

// godbus 5.1's Object.CallWithContext drops the interactive authorization flag.
// Build these two calls directly so NetworkManager may prompt using the user's Polkit agent.
func nmInteractiveCall(ctx context.Context, conn *dbus.Conn, path dbus.ObjectPath, iface, name string, args ...interface{}) *dbus.Call {
	headers := map[dbus.HeaderField]dbus.Variant{
		dbus.FieldPath:        dbus.MakeVariant(path),
		dbus.FieldDestination: dbus.MakeVariant(nmService),
		dbus.FieldInterface:   dbus.MakeVariant(iface),
		dbus.FieldMember:      dbus.MakeVariant(name),
	}
	if len(args) > 0 {
		headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.SignatureOf(args...))
	}
	msg := &dbus.Message{Type: dbus.TypeMethodCall, Flags: dbus.FlagAllowInteractiveAuthorization, Headers: headers, Body: args}
	return <-conn.SendWithContext(ctx, msg, nil).Done
}

func connectSettingsWiFi(ctx context.Context, request wifiConnectRequest) error {
	if _, err := os.Stat("/etc/miracleos/live-test-only"); err == nil {
		request.owner = "miracle"
	}
	return classifyWiFiPermission(connectWiFi(ctx, request))
}

func classifyWiFiPermission(err error) error {
	if err != nil {
		message := strings.ToLower(err.Error())
		if busErr, ok := err.(dbus.Error); ok {
			message += " " + strings.ToLower(busErr.Name)
		}
		if strings.Contains(message, "permissiondenied") || strings.Contains(message, "accessdenied") ||
			strings.Contains(message, "notauthorized") || strings.Contains(message, "not authorized") ||
			strings.Contains(message, "permission denied") {
			return errWiFiPermission
		}
	}
	return err
}

func connectWiFi(ctx context.Context, request wifiConnectRequest) error {
	// NetworkManager can activate an already stored profile without asking for its secret.
	if !request.hidden && request.password == "" {
		if request.owner == "" {
			return exec.CommandContext(ctx, "nmcli", "--colors", "no", "--wait", "35", "device", "wifi", "connect", request.bssid, "ifname", request.device).Run()
		}
		// nmcli device wifi connect may create a system-wide profile. In the
		// live session activate an exact saved profile explicitly, or create
		// a private profile via D-Bus below for open and OWE networks.
		found, err := activateSavedWiFi(ctx, request)
		if found || err != nil {
			return err
		}
	}
	profile, err := makeWiFiProfile(request)
	if err != nil {
		return err
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	return activateWiFiProfile(ctx, conn, request, profile)
}

func activateSavedWiFi(ctx context.Context, request wifiConnectRequest) (bool, error) {
	raw, err := exec.CommandContext(ctx, "nmcli", "--colors", "no", "-t", "-f", "UUID,TYPE", "connection", "show").Output()
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		f := splitNMFields(line)
		if len(f) != 2 || (f[1] != "802-11-wireless" && f[1] != "wifi") {
			continue
		}
		ssid, err := exec.CommandContext(ctx, "nmcli", "--colors", "no", "--escape", "no", "-g", "802-11-wireless.ssid", "connection", "show", "uuid", f[0]).Output()
		if err != nil || strings.TrimSuffix(string(ssid), "\n") != request.ssid {
			continue
		}
		return true, exec.CommandContext(ctx, "nmcli", "--colors", "no", "--wait", "35", "connection", "up", "uuid", f[0], "ifname", request.device, "ap", request.bssid).Run()
	}
	return false, nil
}

func activateWiFiProfile(ctx context.Context, conn *dbus.Conn, request wifiConnectRequest, profile nmSettings) error {
	root := dbus.ObjectPath("/org/freedesktop/NetworkManager")
	manager := conn.Object(nmService, root)
	var device dbus.ObjectPath
	if err := manager.CallWithContext(ctx, nmService+".GetDeviceByIpIface", 0, request.device).Store(&device); err != nil {
		return err
	}
	ap := dbus.ObjectPath("/")
	if !request.hidden {
		var paths []dbus.ObjectPath
		err := conn.Object(nmService, device).CallWithContext(ctx, nmService+".Device.Wireless.GetAllAccessPoints", 0).Store(&paths)
		if err != nil {
			return err
		}
		for _, path := range paths {
			address, err := nmProperty(ctx, conn.Object(nmService, path), nmService+".AccessPoint", "HwAddress")
			if hardware, ok := address.Value().(string); err == nil && ok && strings.EqualFold(request.bssid, hardware) {
				ap = path
				break
			}
		}
		if ap == "/" {
			return errors.New("WLAN nicht mehr verfügbar")
		}
	}
	call := func(path dbus.ObjectPath, iface, name string, args ...interface{}) *dbus.Call {
		if request.owner != "" {
			return conn.Object(nmService, path).CallWithContext(ctx, iface+"."+name, 0, args...)
		}
		return nmInteractiveCall(ctx, conn, path, iface, name, args...)
	}
	var saved, active dbus.ObjectPath
	var result map[string]dbus.Variant
	// Credentials travel only through the system bus, never in argv or the HTML bridge.
	// An unsuccessful new profile is not saved; NetworkManager applies its existing policies.
	err := call(root, nmService, "AddAndActivateConnection2", profile, device, ap,
		map[string]dbus.Variant{"persist": dbus.MakeVariant("volatile")}).Store(&saved, &active, &result)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	connected := false
	defer func() {
		if !connected {
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = manager.CallWithContext(cleanup, nmService+".DeactivateConnection", 0, active).Err
		}
	}()
	for {
		value, err := nmProperty(ctx, conn.Object(nmService, active), nmService+".Connection.Active", "State")
		if err != nil {
			return err
		}
		switch value.Value() {
		case uint32(2): // activated
			connected = true
			if err := call(saved, nmService+".Settings.Connection", "Save").Err; err != nil {
				return errWiFiSave
			}
			return nil
		case uint32(3), uint32(4): // deactivating / deactivated
			return errors.New("WLAN konnte nicht aktiviert werden")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
