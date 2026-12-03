package bluetooth

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

const testAdapter dbus.ObjectPath = "/org/bluez/hci0"
const testDevice dbus.ObjectPath = testAdapter + "/dev_12_34_56_78_9A_BC"

func variants(values map[string]any) map[string]dbus.Variant {
	out := map[string]dbus.Variant{}
	for k, v := range values {
		out[k] = dbus.MakeVariant(v)
	}
	return out
}

func TestSnapshotSelectsPoweredAdapterAndSortsDevices(t *testing.T) {
	other := dbus.ObjectPath("/org/bluez/hci1")
	objects := managedObjects{
		testAdapter:      {adapter: variants(map[string]any{"Powered": false})},
		other:            {adapter: variants(map[string]any{"Powered": true})},
		testDevice:       {device: variants(map[string]any{"Adapter": testAdapter, "Alias": "Other adapter"})},
		other + "/dev_1": {device: variants(map[string]any{"Adapter": other, "Alias": "ZTastatur", "Connected": true, "Paired": true})},
		other + "/dev_2": {device: variants(map[string]any{"Adapter": other, "Name": "Kopfhörer", "Paired": true})},
		other + "/dev_3": {device: variants(map[string]any{"Adapter": other, "Alias": "12:34:56:78:9A:BC", "Address": "12:34:56:78:9A:BC", "Name": "Box"})},
	}
	snapshot := readSnapshot(objects)
	if snapshot.Adapter != other || !snapshot.Powered || len(snapshot.Devices) != 3 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	got := []string{snapshot.Devices[0].Name, snapshot.Devices[1].Name, snapshot.Devices[2].Name}
	if !reflect.DeepEqual(got, []string{"ZTastatur", "Kopfhörer", "Box"}) {
		t.Fatal(got)
	}
	if empty := readSnapshot(nil); empty.Adapter != "" || len(empty.Devices) != 0 {
		t.Fatal("missing adapter should remain distinguishable")
	}
}

func TestPairingAgentRejectsOtherSendersAndDevices(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	d := Device{Path: testDevice, Name: "Test Headphones"}
	methods := pairingMethods(ctx, cancel, ":1.12", d, func(_ context.Context, p Prompt) (string, bool) {
		calls++
		if p.Kind == ConfirmCode && p.Code != "001234" {
			t.Fatalf("wrong displayed code: %+v", p)
		}
		return "001234", true
	})
	confirm := methods["RequestConfirmation"].(func(dbus.Sender, dbus.ObjectPath, uint32) *dbus.Error)
	if confirm(":1.99", d.Path, 1234) == nil || confirm(":1.12", "/different", 1234) == nil || calls != 0 {
		t.Fatal("foreign requests reached the prompt")
	}
	if err := confirm(":1.12", d.Path, 1234); err != nil || calls != 1 {
		t.Fatalf("valid confirmation: %v, %d", err, calls)
	}
	key := methods["RequestPasskey"].(func(dbus.Sender, dbus.ObjectPath) (uint32, *dbus.Error))
	if k, e := key(":1.12", d.Path); e != nil || k != 1234 {
		t.Fatalf("passkey: %d %v", k, e)
	}
	if e := methods["AuthorizeService"].(func(dbus.Sender, dbus.ObjectPath, string) *dbus.Error)(":1.12", d.Path, "not-authorized"); e == nil {
		t.Fatal("unexpected service authorization")
	}
	cancel()
	if confirm(":1.12", d.Path, 1234) == nil {
		t.Fatal("late callback after canceled pair")
	}
}

func TestBlueZWorkflowOnPrivateBus(t *testing.T) {
	if os.Getenv("MIRACLEOS_TEST_BLUETOOTH_DBUS") != "1" {
		t.Skip("requires a dedicated test D-Bus")
	}
	var options []dbus.ConnOption
	if os.Getenv("MIRACLEOS_TEST_BLUETOOTH_DBUS_ANONYMOUS") == "1" {
		options = append(options, dbus.WithAuth(dbus.AuthAnonymous()))
	}
	server, err := dbus.ConnectSessionBus(options...)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	clientConn, err := dbus.ConnectSessionBus(options...)
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()
	if reply, err := server.RequestName(service, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("mock name: %v %v", reply, err)
	}
	c := &Client{conn: clientConn}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	events := make(chan string, 16)
	failure := func(why string) *dbus.Error { return dbus.MakeFailedError(fmt.Errorf("%s", why)) }
	export := func(path dbus.ObjectPath, iface string, methods map[string]any) {
		if err := server.ExportMethodTable(methods, path, iface); err != nil {
			t.Fatal(err)
		}
	}
	export("/", "org.freedesktop.DBus.ObjectManager", map[string]any{
		"GetManagedObjects": func() (managedObjects, *dbus.Error) {
			return managedObjects{testAdapter: {adapter: variants(map[string]any{"Powered": true})}, testDevice: {device: variants(map[string]any{"Adapter": testAdapter, "Name": "Test Headphones"})}}, nil
		},
	})
	export(testAdapter, properties, map[string]any{"Set": func(iface, key string, value dbus.Variant) *dbus.Error {
		if iface != adapter || key != "Powered" || value.Value() != true {
			return failure("wrong power request")
		}
		events <- "power"
		return nil
	}})
	export(testAdapter, adapter, map[string]any{
		"StartDiscovery": func() *dbus.Error { events <- "scan"; return nil },
		"StopDiscovery":  func() *dbus.Error { events <- "stop"; return nil },
		"RemoveDevice": func(path dbus.ObjectPath) *dbus.Error {
			if path != testDevice {
				return failure("wrong removal target")
			}
			events <- "remove"
			return nil
		},
	})
	export("/org/bluez", manager, map[string]any{
		"RegisterAgent": func(path dbus.ObjectPath, cap string) *dbus.Error {
			if path != agentPath || cap != "KeyboardDisplay" {
				return failure("wrong pairing agent")
			}
			events <- "register"
			return nil
		},
		"UnregisterAgent": func(path dbus.ObjectPath) *dbus.Error {
			if path != agentPath {
				return failure("wrong agent removal")
			}
			events <- "unregister"
			return nil
		},
	})
	export(testDevice, device, map[string]any{
		"Pair": func(sender dbus.Sender) *dbus.Error {
			if err := server.Object(string(sender), agentPath).CallWithContext(ctx, agent+".RequestConfirmation", 0, testDevice, uint32(1234)).Err; err != nil {
				return dbus.MakeFailedError(err)
			}
			events <- "pair"
			return nil
		},
		"Connect":    func() *dbus.Error { events <- "connect"; return nil },
		"Disconnect": func() *dbus.Error { events <- "disconnect"; return nil },
	})
	s, err := c.Snapshot(ctx)
	if err != nil || len(s.Devices) != 1 {
		t.Fatalf("snapshot: %+v %v", s, err)
	}
	d := s.Devices[0]
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	check(c.Power(ctx, s.Adapter, true))
	check(c.StartScan(ctx, s.Adapter))
	check(c.StopScan(ctx))
	check(c.Pair(ctx, d, func(_ context.Context, p Prompt) (string, bool) {
		return "", p.Kind == ConfirmCode && p.Code == "001234" && p.Device == d.Name
	}))
	check(c.Disconnect(ctx, d))
	check(c.Forget(ctx, s.Adapter, d))
	for _, want := range []string{"power", "scan", "stop", "register", "pair", "connect", "unregister", "disconnect", "remove"} {
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("operation %s, expected %s", got, want)
			}
		default:
			t.Fatalf("no operation %s", want)
		}
	}
}
