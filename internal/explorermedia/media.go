// Package explorermedia provides desktop access to removable media.
package explorermedia

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"
)

const (
	service             = "org.freedesktop.UDisks2"
	root                = "/org/freedesktop/UDisks2"
	driveInterface      = service + ".Drive"
	blockInterface      = service + ".Block"
	filesystemInterface = service + ".Filesystem"
)

type Volume struct {
	Object                    dbus.ObjectPath
	Device, Label, MountPoint string
	Optical, Data             bool
	AudioTracks               uint32
	MediaDetected             uint64
}

func (v Volume) AudioOnly() bool { return v.Optical && v.AudioTracks > 0 && !v.Data }

type managedObjects map[dbus.ObjectPath]map[string]map[string]dbus.Variant

func get[T any](props map[string]dbus.Variant, key string) T {
	value, _ := props[key].Value().(T)
	return value
}

func fromDBusBytes(b []byte) string { return string(bytes.TrimRight(b, "\x00")) }

func decodeVolumes(objects managedObjects) []Volume {
	var out []Volume
	for object, interfaces := range objects {
		block := interfaces[blockInterface]
		if block == nil || get[bool](block, "HintIgnore") || get[bool](block, "HintSystem") {
			continue
		}
		drive := objects[get[dbus.ObjectPath](block, "Drive")][driveInterface]
		if drive == nil {
			continue
		}
		optical := get[bool](drive, "Optical")
		audio := get[uint32](drive, "OpticalNumAudioTracks")
		fs := interfaces[filesystemInterface]
		if optical {
			if get[bool](drive, "OpticalBlank") || (audio == 0 && fs == nil) {
				continue
			}
		} else if get[string](drive, "ConnectionBus") != "usb" || fs == nil {
			continue
		}
		device := fromDBusBytes(get[[]byte](block, "Device"))
		if !strings.HasPrefix(device, "/dev/") {
			continue
		}
		label := get[string](block, "IdLabel")
		if optical && audio > 0 {
			label = "Audio-CD"
		} else if label == "" {
			if optical {
				label = "Daten-CD/DVD"
			} else {
				label = "USB-Laufwerk"
			}
		}
		points := get[[][]byte](fs, "MountPoints")
		var mountPoint string
		for _, raw := range points {
			p := fromDBusBytes(raw)
			if filepath.IsAbs(p) && p != "/" {
				mountPoint = p
				break
			}
		}
		out = append(out, Volume{Object: object, Device: device, Label: label, MountPoint: mountPoint,
			Optical: optical, AudioTracks: audio, Data: optical && fs != nil,
			MediaDetected: get[uint64](drive, "TimeMediaDetected")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Device < out[j].Device })
	return out
}

// Client uses the system bus by default. A separate bus may be passed for tests
// so real removable devices or system permissions are never touched.
type Client struct {
	conn *dbus.Conn
}

func OnConnection(conn *dbus.Conn) Client { return Client{conn: conn} }

func (c Client) connection() (*dbus.Conn, error) {
	if c.conn != nil {
		return c.conn, nil
	}
	return dbus.SystemBus()
}

func (c Client) List(ctx context.Context) ([]Volume, error) {
	conn, err := c.connection()
	if err != nil {
		return nil, err
	}
	var objects managedObjects
	err = conn.Object(service, root).CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objects)
	if err != nil {
		return nil, err
	}
	return decodeVolumes(objects), nil
}

func (c Client) Mount(ctx context.Context, volume Volume) (string, error) {
	if volume.MountPoint != "" {
		return volume.MountPoint, nil
	}
	conn, err := c.connection()
	if err != nil {
		return "", err
	}
	options := map[string]dbus.Variant{}
	if volume.Optical {
		options["options"] = dbus.MakeVariant("ro")
	}
	var path string
	err = conn.Object(service, volume.Object).CallWithContext(ctx, filesystemInterface+".Mount", 0, options).Store(&path)
	if err != nil {
		// If another app mounted the volume since the sidebar's last poll,
		// open the resulting mount instead of reporting a false failure.
		var mountErr dbus.Error
		if errors.As(err, &mountErr) && mountErr.Name == service+".Error.AlreadyMounted" {
			if volumes, listErr := c.List(ctx); listErr == nil {
				for _, item := range volumes {
					if item.Object == volume.Object && item.MountPoint != "" {
						return item.MountPoint, nil
					}
				}
			}
		}
		return "", err
	}
	if !filepath.IsAbs(path) || path == "/" {
		return "", fmt.Errorf("ungültiger Einhängepunkt")
	}
	return path, nil
}

type Track struct {
	Number  int
	Seconds int
}

var tocLine = regexp.MustCompile(`^\s*(\d{1,2})\.\s+(\d+)\s+\[\d+:\d+\.\d+\]`)

func parseTOC(output string) []Track {
	var tracks []Track
	seen := map[int]bool{}
	for _, line := range strings.Split(output, "\n") {
		row := tocLine.FindStringSubmatch(line)
		if len(row) == 0 {
			continue
		}
		number, _ := strconv.Atoi(row[1])
		sectors, err := strconv.Atoi(row[2])
		if number == 0 || seen[number] || err != nil || sectors <= 0 {
			continue
		}
		seen[number] = true
		tracks = append(tracks, Track{Number: number, Seconds: sectors / 75})
	}
	return tracks
}

func runCD(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "cdparanoia", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd.CombinedOutput()
}

func ReadTracks(ctx context.Context, volume Volume) ([]Track, error) {
	output, err := runCD(ctx, "-d", volume.Device, "-Q")
	if err != nil {
		return nil, fmt.Errorf("Titel konnten nicht gelesen werden: %w", err)
	}
	tracks := parseTOC(string(output))
	if len(tracks) == 0 || (volume.AudioTracks > 0 && len(tracks) != int(volume.AudioTracks)) {
		return nil, fmt.Errorf("die Titelliste der Audio-CD ist nicht vollständig")
	}
	return tracks, nil
}

// ExportProgress is emitted just before the drive starts extracting a track,
// and once after all WAV files have been verified. Completed counts whole,
// verified files, so the progress bar cannot overstate what has been copied.
type ExportProgress struct {
	TrackNumber int // zero when extraction has completed
	Completed   int
	Total       int
}

// Export creates a private temporary directory and returns it only after every
// track has been extracted. The caller can then open it in the normal file view.
func Export(ctx context.Context, volume Volume, tracks []Track, progress func(ExportProgress)) (dir string, err error) {
	if len(tracks) == 0 {
		return "", fmt.Errorf("keine Titel zum Kopieren")
	}
	current, err := ReadTracks(ctx, volume)
	if err != nil {
		return "", err
	}
	if len(current) != len(tracks) {
		return "", fmt.Errorf("die Audio-CD wurde gewechselt")
	}
	for i := range current {
		if current[i] != tracks[i] {
			return "", fmt.Errorf("die Audio-CD wurde gewechselt")
		}
	}
	temp, err := os.MkdirTemp("", "miracleos-audio-cd-")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(temp)
		}
	}()
	for i, track := range tracks {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if progress != nil {
			progress(ExportProgress{TrackNumber: track.Number, Completed: i, Total: len(tracks)})
		}
		file := filepath.Join(temp, fmt.Sprintf("Titel %02d.wav", track.Number))
		if _, err := runCD(ctx, "-d", volume.Device, "-q", "-X", "-w", "--", strconv.Itoa(track.Number), file); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
			return "", fmt.Errorf("Titel %d konnte nicht kopiert werden: %w", track.Number, err)
		}
		if err := checkWAV(file); err != nil {
			return "", fmt.Errorf("Titel %d: %w", track.Number, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if progress != nil {
		progress(ExportProgress{Completed: len(tracks), Total: len(tracks)})
	}
	return temp, nil
}

func checkWAV(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	header := make([]byte, 12)
	_, err = io.ReadFull(file, header)
	if err != nil || info.Size() <= 44 || string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" {
		return fmt.Errorf("keine vollständige WAV-Datei erzeugt")
	}
	return nil
}
