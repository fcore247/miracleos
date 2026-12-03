package explorermedia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

func variants(props map[string]any) map[string]dbus.Variant {
	out := map[string]dbus.Variant{}
	for k, v := range props {
		out[k] = dbus.MakeVariant(v)
	}
	return out
}

func TestDecodeVolumes(t *testing.T) {
	objects := managedObjects{}
	add := func(device, bus, label string, optical, blank, fs, system bool, tracks uint32, mounts ...string) {
		drive := dbus.ObjectPath(root + "/drives/" + device)
		objects[drive] = map[string]map[string]dbus.Variant{driveInterface: variants(map[string]any{
			"ConnectionBus": bus, "Optical": optical, "OpticalBlank": blank,
			"OpticalNumAudioTracks": tracks, "TimeMediaDetected": uint64(42),
		})}
		props := map[string]map[string]dbus.Variant{blockInterface: variants(map[string]any{
			"Drive": drive, "Device": []byte("/dev/" + device + "\x00"), "IdLabel": label, "HintSystem": system,
		})}
		if fs {
			points := [][]byte{}
			for _, m := range mounts {
				points = append(points, []byte(m+"\x00"))
			}
			props[filesystemInterface] = variants(map[string]any{"MountPoints": points})
		}
		objects[dbus.ObjectPath(root+"/block_devices/"+device)] = props
	}
	add("sr0", "sata", "", true, false, false, false, 12)
	add("sr1", "usb", "", true, false, true, false, 0)
	add("sr2", "usb", "", true, false, false, false, 0)
	add("sr3", "sata", "", true, true, false, false, 0)
	add("sr4", "sata", "Mixed mode", true, false, true, false, 2)
	add("sda1", "sata", "Linux", false, false, true, true, 0, "/")
	add("sdb1", "usb", "Backup Stick", false, false, true, false, 0, "/media/flori/Backup Stick")
	add("sdc1", "usb", "Encrypted", false, false, false, false, 0)
	got := decodeVolumes(objects)
	if len(got) != 4 {
		t.Fatalf("Unexpected devices: %+v", got)
	}
	if got[0].Label != "Backup Stick" || got[0].MountPoint != "/media/flori/Backup Stick" || got[0].Optical {
		t.Errorf("USB was misclassified: %+v", got[0])
	}
	if got[1].Device != "/dev/sr0" || !got[1].AudioOnly() || got[1].AudioTracks != 12 || got[1].MediaDetected != 42 {
		t.Errorf("Audio CD was misclassified: %+v", got[1])
	}
	if got[2].AudioOnly() || !got[2].Data || got[2].Label != "Daten-CD/DVD" {
		t.Errorf("Data CD was misclassified: %+v", got[2])
	}
	if got[3].AudioOnly() || !got[3].Data || got[3].AudioTracks != 2 {
		t.Errorf("Mixed-mode CD was misclassified: %+v", got[3])
	}
}

const sampleTOC = `Table of contents (audio tracks only):
track        length               begin        copy pre ch
===========================================================
  1.    14870 [03:18.20]        0 [00:00.00]    no   no  2
  2.    23491 [05:13.16]    14870 [03:18.20]    no   no  2
TOTAL   38361 [08:31.36]    (audio only)
`

func TestParseTOC(t *testing.T) {
	want := []Track{{1, 198}, {2, 313}}
	if got := parseTOC(sampleTOC + "  2.    23491 [05:13.16]\n -1. 75 [00:01.00]\n"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func fakeCDParanoia(t *testing.T) Volume {
	t.Helper()
	fake := t.TempDir()
	t.Setenv("PATH", fake+":"+os.Getenv("PATH"))
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("FAIL_TRACK", "")
	script := fmt.Sprintf(`#!/bin/sh
set -eu
[ "$1" = "-d" ] && [ "$2" = "/dev/sr0" ]
shift 2
if [ "$1" = "-Q" ]; then
cat >&2 <<'TOC'
%sTOC
exit 0
fi
[ "$1" = "-q" ] && [ "$2" = "-X" ] && [ "$3" = "-w" ] && [ "$4" = "--" ]
if [ "$5" = "$FAIL_TRACK" ]; then exit 13; fi
printf 'RIFFxxxxWAVE12345678901234567890123456789012345678901234567890' > "$6"
`, sampleTOC)
	if err := os.WriteFile(filepath.Join(fake, "cdparanoia"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return Volume{Device: "/dev/sr0", Optical: true, AudioTracks: 2}
}

func TestExportCreatesNumberedWAVs(t *testing.T) {
	volume := fakeCDParanoia(t)
	tracks, err := ReadTracks(context.Background(), volume)
	if err != nil {
		t.Fatal(err)
	}
	var calls []ExportProgress
	dir, err := Export(context.Background(), volume, tracks, func(p ExportProgress) {
		calls = append(calls, p)
		entries, err := os.ReadDir(os.TempDir())
		if err != nil || len(entries) != 1 {
			t.Fatalf("private export folder missing during progress: %v, %v", entries, err)
		}
		files, err := os.ReadDir(filepath.Join(os.TempDir(), entries[0].Name()))
		if err != nil || len(files) != p.Completed {
			t.Fatalf("progress should count only completed WAV files: %+v, %v, %v", p, files, err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dir, os.TempDir()+"/miracleos-audio-cd-") || !reflect.DeepEqual(calls, []ExportProgress{{1, 0, 2}, {2, 1, 2}, {0, 2, 2}}) {
		t.Fatalf("unexpected directory/progress: %q, %v", dir, calls)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("expected a private temporary directory: %v, %v", info, err)
	}
	for i := 1; i <= 2; i++ {
		if err := checkWAV(filepath.Join(dir, fmt.Sprintf("Titel %02d.wav", i))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFailedOrChangedDiscNeverReturnsPartialExport(t *testing.T) {
	volume := fakeCDParanoia(t)
	t.Setenv("FAIL_TRACK", "2")
	tracks, err := ReadTracks(context.Background(), volume)
	if err != nil {
		t.Fatal(err)
	}
	if path, err := Export(context.Background(), volume, tracks, nil); path != "" || err == nil {
		t.Fatalf("unexpected success: %q, %v", path, err)
	}
	tracks[0].Seconds++
	if path, err := Export(context.Background(), volume, tracks, nil); path != "" || err == nil {
		t.Fatalf("accepted a changed disc: %q, %v", path, err)
	}
	entries, err := os.ReadDir(os.TempDir())
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial output left: %v, %v", entries, err)
	}
}

func TestExportCancelDoesNotKeepPartialTracks(t *testing.T) {
	volume := fakeCDParanoia(t)
	tracks, err := ReadTracks(context.Background(), volume)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var progress []ExportProgress
	path, err := Export(ctx, volume, tracks, func(p ExportProgress) {
		progress = append(progress, p)
		if p.TrackNumber == 2 {
			cancel()
		}
	})
	if path != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("wanted canceled export, got %q, %v", path, err)
	}
	entries, err := os.ReadDir(os.TempDir())
	if err != nil || len(entries) != 0 || !reflect.DeepEqual(progress, []ExportProgress{{1, 0, 2}, {2, 1, 2}}) {
		t.Fatalf("canceled export leaked partials or reported success: %v, %v, %v", entries, progress, err)
	}
}
