// Package bluetooth implements MiracleOS' native BlueZ control surface.
package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
)

const (
	service                        = "org.bluez"
	adapter                        = service + ".Adapter1"
	device                         = service + ".Device1"
	properties                     = "org.freedesktop.DBus.Properties"
	manager                        = service + ".AgentManager1"
	agent                          = service + ".Agent1"
	cleanupTimeout                 = 2 * time.Second
	agentPath      dbus.ObjectPath = "/org/miracleos/SettingsBluetoothAgent"
)

var (
	ErrNoAdapter        = errors.New("kein Bluetooth-Adapter verfügbar")
	ErrNoDevice         = errors.New("Gerät ist nicht mehr verfügbar")
	ErrCanceled         = errors.New("Kopplung abgebrochen")
	ErrConnectAfterPair = errors.New("gekoppelt, aber nicht verbunden")
)

type Device struct {
	Path                dbus.ObjectPath
	Name, Address, Icon string
	Paired, Connected   bool
}

type Snapshot struct {
	Adapter dbus.ObjectPath
	Powered bool
	Devices []Device
}

type managedObjects map[dbus.ObjectPath]map[string]map[string]dbus.Variant

type Client struct {
	conn     *dbus.Conn
	scanning dbus.ObjectPath // changes are serialized by the caller
}

func Open() (*Client, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) Snapshot(ctx context.Context) (Snapshot, error) {
	var objects managedObjects
	if err := c.call(ctx, "/", "org.freedesktop.DBus.ObjectManager.GetManagedObjects").Store(&objects); err != nil {
		return Snapshot{}, err
	}
	return readSnapshot(objects), nil
}

func readSnapshot(objects managedObjects) Snapshot {
	var state Snapshot
	for path, entry := range objects {
		settings := entry[adapter]
		if settings == nil {
			continue
		}
		powered := boolOf(settings, "Powered")
		if state.Adapter == "" || powered && !state.Powered || powered == state.Powered && path < state.Adapter {
			state.Adapter, state.Powered = path, powered
		}
	}
	if state.Adapter == "" {
		return state
	}
	for path, entry := range objects {
		p := entry[device]
		if p == nil || p["Adapter"].Value() != state.Adapter {
			continue
		}
		address, name := stringOf(p, "Address"), stringOf(p, "Alias")
		if name == "" || name == address {
			name = stringOf(p, "Name")
		}
		if name == "" {
			name = address
		}
		if name == "" {
			name = "Unbekanntes Gerät"
		}
		state.Devices = append(state.Devices, Device{path, name, address, stringOf(p, "Icon"), boolOf(p, "Paired"), boolOf(p, "Connected")})
	}
	sort.Slice(state.Devices, func(i, j int) bool {
		a, b := state.Devices[i], state.Devices[j]
		if a.Connected != b.Connected {
			return a.Connected
		}
		if a.Paired != b.Paired {
			return a.Paired
		}
		if strings.EqualFold(a.Name, b.Name) {
			return a.Path < b.Path
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return state
}

func boolOf(p map[string]dbus.Variant, key string) bool {
	v, _ := p[key].Value().(bool)
	return v
}
func stringOf(p map[string]dbus.Variant, key string) string {
	v, _ := p[key].Value().(string)
	return v
}

func (c *Client) call(ctx context.Context, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	return c.conn.Object(service, path).CallWithContext(ctx, method, 0, args...)
}

func (c *Client) Power(ctx context.Context, path dbus.ObjectPath, enabled bool) error {
	if path == "" {
		return ErrNoAdapter
	}
	if !enabled && c.scanning == path {
		_ = c.StopScan(ctx)
	}
	return c.call(ctx, path, properties+".Set", adapter, "Powered", dbus.MakeVariant(enabled)).Err
}
func (c *Client) StartScan(ctx context.Context, path dbus.ObjectPath) error {
	if path == "" {
		return ErrNoAdapter
	}
	if c.scanning != "" {
		return nil
	}
	if err := c.call(ctx, path, adapter+".StartDiscovery").Err; err != nil {
		return err
	}
	c.scanning = path
	return nil
}
func (c *Client) StopScan(ctx context.Context) error {
	if c.scanning == "" {
		return nil
	}
	err := c.call(ctx, c.scanning, adapter+".StopDiscovery").Err
	if err == nil {
		c.scanning = ""
	}
	return err
}

func (c *Client) Connect(ctx context.Context, d Device) error {
	if d.Path == "" {
		return ErrNoDevice
	}
	err := c.call(ctx, d.Path, device+".Connect").Err
	if ErrorName(err) == service+".Error.AlreadyConnected" {
		return nil
	}
	return err
}
func (c *Client) Disconnect(ctx context.Context, d Device) error {
	if d.Path == "" {
		return ErrNoDevice
	}
	return c.call(ctx, d.Path, device+".Disconnect").Err
}
func (c *Client) Forget(ctx context.Context, path dbus.ObjectPath, d Device) error {
	if path == "" {
		return ErrNoAdapter
	}
	if d.Path == "" {
		return ErrNoDevice
	}
	return c.call(ctx, path, adapter+".RemoveDevice", d.Path).Err
}

type PromptKind string

const (
	ConfirmCode PromptKind = "confirm"
	ConfirmPair PromptKind = "authorize"
	PIN         PromptKind = "pin"
	Passkey     PromptKind = "passkey"
	ShowCode    PromptKind = "display"
)

type Prompt struct {
	Kind         PromptKind
	Device, Code string
}
type PromptHandler func(context.Context, Prompt) (value string, accepted bool)

// Pair registers a temporary agent for this application, never the default
// agent. It serves only a user-selected device and rejects calls not coming
// from the bus owner of org.bluez. No PIN, confirmation, or trust is assumed.
func (c *Client) Pair(ctx context.Context, d Device, prompt PromptHandler) error {
	if d.Path == "" {
		return ErrNoDevice
	}
	var owner string
	if err := c.conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, service).Store(&owner); err != nil {
		return err
	}
	active, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := c.conn.ExportMethodTable(pairingMethods(active, cancel, dbus.Sender(owner), d, prompt), agentPath, agent); err != nil {
		return err
	}
	defer c.conn.Export(nil, agentPath, agent)
	if err := c.call(ctx, "/org/bluez", manager+".RegisterAgent", agentPath, "KeyboardDisplay").Err; err != nil {
		return err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), cleanupTimeout)
		defer stop()
		_ = c.call(cleanup, "/org/bluez", manager+".UnregisterAgent", agentPath).Err
	}()
	err := c.call(active, d.Path, device+".Pair").Err
	if active.Err() != nil {
		cleanup, stop := context.WithTimeout(context.Background(), cleanupTimeout)
		defer stop()
		_ = c.call(cleanup, d.Path, device+".CancelPairing").Err
		return ErrCanceled
	}
	if err != nil {
		return err
	}
	// In the common case Pair has already connected the device.
	if err := c.Connect(ctx, d); err != nil && ErrorName(err) != service+".Error.AlreadyConnected" {
		return ErrConnectAfterPair
	}
	return nil
}

func pairingMethods(ctx context.Context, cancel context.CancelFunc, owner dbus.Sender, d Device, prompt PromptHandler) map[string]any {
	rejected := func() *dbus.Error {
		return dbus.NewError(service+".Error.Rejected", []any{"Pairing was not approved"})
	}
	ask := func(sender dbus.Sender, from dbus.ObjectPath, kind PromptKind, code string) (string, *dbus.Error) {
		if sender != owner || from != d.Path || ctx.Err() != nil || prompt == nil {
			return "", rejected()
		}
		value, ok := prompt(ctx, Prompt{kind, d.Name, code})
		if !ok || ctx.Err() != nil {
			return "", rejected()
		}
		return value, nil
	}
	show := func(sender dbus.Sender, from dbus.ObjectPath, code string) *dbus.Error {
		_, err := ask(sender, from, ShowCode, code)
		return err
	}
	return map[string]any{
		"Release": func(sender dbus.Sender) *dbus.Error {
			if sender != owner {
				return rejected()
			}
			cancel()
			return nil
		},
		"Cancel": func(sender dbus.Sender) *dbus.Error {
			if sender != owner {
				return rejected()
			}
			cancel()
			return nil
		},
		"RequestPinCode": func(sender dbus.Sender, path dbus.ObjectPath) (string, *dbus.Error) {
			value, err := ask(sender, path, PIN, "")
			if err != nil {
				return "", err
			}
			if len(value) < 1 || len(value) > 16 || !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\r\n") {
				return "", rejected()
			}
			return value, nil
		},
		"RequestPasskey": func(sender dbus.Sender, path dbus.ObjectPath) (uint32, *dbus.Error) {
			value, err := ask(sender, path, Passkey, "")
			if err != nil {
				return 0, err
			}
			if value == "" || len(value) > 6 {
				return 0, rejected()
			}
			for _, digit := range value {
				if digit < '0' || digit > '9' {
					return 0, rejected()
				}
			}
			key, errParse := strconv.ParseUint(value, 10, 32)
			if errParse != nil || key > 999999 {
				return 0, rejected()
			}
			return uint32(key), nil
		},
		"DisplayPinCode": func(sender dbus.Sender, path dbus.ObjectPath, code string) *dbus.Error {
			return show(sender, path, code)
		},
		"DisplayPasskey": func(sender dbus.Sender, path dbus.ObjectPath, key uint32, _ uint16) *dbus.Error {
			return show(sender, path, fmt.Sprintf("%06d", key))
		},
		"RequestConfirmation": func(sender dbus.Sender, path dbus.ObjectPath, key uint32) *dbus.Error {
			_, err := ask(sender, path, ConfirmCode, fmt.Sprintf("%06d", key))
			return err
		},
		"RequestAuthorization": func(sender dbus.Sender, path dbus.ObjectPath) *dbus.Error {
			_, err := ask(sender, path, ConfirmPair, "")
			return err
		},
		"AuthorizeService": func(_ dbus.Sender, _ dbus.ObjectPath, _ string) *dbus.Error {
			return rejected()
		},
	}
}

func ErrorName(err error) string {
	var e dbus.Error
	if errors.As(err, &e) {
		return e.Name
	}
	return ""
}
