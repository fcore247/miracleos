package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MiracleOS-Team/desktop/internal/explorermedia"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

type explorerMedia struct {
	sidebar       *gtk.Box
	client        explorermedia.Client
	buttons       map[string]*gtk.Button
	ctx           context.Context
	volumes       []explorermedia.Volume
	audioPaths    map[string]bool
	audio         map[string]*explorerAudioCD
	exportFolders map[string]bool
	mountRequest  uint64
}

type explorerAudioCD struct {
	volume       explorermedia.Volume
	tracks       []explorermedia.Track
	loading      bool
	exporting    bool
	progress     string
	err          string
	cancelRead   context.CancelFunc
	cancelExport context.CancelFunc
}

func (fm *glassFileManager) watchRemovableMedia(sidebar *gtk.Box, client explorermedia.Client) {
	m := &explorerMedia{
		client:        client,
		audioPaths:    map[string]bool{},
		audio:         map[string]*explorerAudioCD{},
		exportFolders: map[string]bool{},
	}
	m.sidebar, _ = gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 2)
	sidebar.PackStart(m.sidebar, false, false, 0)
	fm.media = m
	ctx, cancel := context.WithCancel(context.Background())
	m.ctx = ctx
	fm.window.Connect("destroy", cancel)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		// Avoid poking the hardware from the GTK thread.
		for {
			query, done := context.WithTimeout(ctx, 3*time.Second)
			volumes, err := m.client.List(query)
			done()
			if err == nil {
				glib.IdleAdd(func() {
					if fm.alive.Load() && !slices.Equal(volumes, m.volumes) {
						fm.setRemovableMedia(volumes)
					}
				})
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (fm *glassFileManager) setRemovableMedia(volumes []explorermedia.Volume) {
	m := fm.media
	m.volumes = volumes
	present := map[string]bool{}
	for _, volume := range volumes {
		if volume.Optical && volume.AudioTracks > 0 {
			m.audioPaths[volume.Device] = true
			present[volume.Device] = true
			if cd := m.audio[volume.Device]; cd != nil && cd.volume.MediaDetected != volume.MediaDetected {
				cd.stop()
				delete(m.audio, volume.Device)
			}
		}
	}
	for path, cd := range m.audio {
		if !present[path] {
			cd.stop()
			delete(m.audio, path)
		}
	}
	m.sidebar.GetChildren().Foreach(func(item interface{}) {
		if w, ok := item.(gtk.IWidget); ok {
			w.ToWidget().Destroy()
		}
	})
	m.buttons = map[string]*gtk.Button{}
	labelCounts := map[string]int{}
	for _, volume := range volumes {
		labelCounts[volume.Label]++
	}
	for _, volume := range volumes {
		button, _ := gtk.ButtonNew()
		menuClass(button, "fm-place")
		row, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 8)
		icon := "drive-removable-media-symbolic"
		if volume.Optical {
			icon = "media-optical-symbolic"
		}
		label := volume.Label
		if labelCounts[label] > 1 {
			label += " (" + filepath.Base(volume.Device) + ")"
		}
		row.PackStart(fmIcon(icon, gtk.ICON_SIZE_MENU), false, false, 0)
		title := menuLabel(label, "fm-place-label")
		title.SetMaxWidthChars(17)
		title.SetLineWrap(true)
		row.PackStart(title, false, false, 0)
		button.Add(row)
		button.SetTooltipText(volume.Device)
		if !volume.Optical && volume.MountPoint != "" {
			fm.enableFileDrop(button, volume.MountPoint)
		}
		button.Connect("clicked", func() {
			fm.search.SetText("")
			if volume.Optical && volume.AudioTracks > 0 {
				fm.navigate(volume.Device, true)
			} else {
				fm.openRemovableVolume(volume)
			}
		})
		m.sidebar.PackStart(button, false, false, 0)
		m.buttons[volume.Device] = button
	}
	fm.markRemovableSelection()
	m.sidebar.ShowAll()
	if fm.isAudioCDPath(fm.current) {
		fm.render()
	}
}

func (fm *glassFileManager) isAudioCDPath(path string) bool {
	return fm.media != nil && fm.media.audioPaths[path]
}

func (fm *glassFileManager) currentAudioVolume() (explorermedia.Volume, bool) {
	for _, volume := range fm.media.volumes {
		if volume.Device == fm.current && volume.Optical && volume.AudioTracks > 0 {
			return volume, true
		}
	}
	return explorermedia.Volume{}, false
}

func (fm *glassFileManager) openRemovableVolume(volume explorermedia.Volume) {
	if volume.MountPoint != "" {
		fm.navigate(volume.MountPoint, true)
		return
	}
	fm.media.mountRequest++
	request := fm.media.mountRequest
	fm.status.SetText("Laufwerk wird geöffnet …")
	go func() {
		ctx, cancel := context.WithTimeout(fm.media.ctx, 90*time.Second)
		defer cancel()
		path, err := fm.media.client.Mount(ctx, volume)
		glib.IdleAdd(func() {
			if !fm.alive.Load() || request != fm.media.mountRequest {
				return
			}
			if err != nil {
				fm.status.SetText("Laufwerk konnte nicht geöffnet werden: " + err.Error())
				return
			}
			fm.search.SetText("")
			fm.navigate(path, true)
		})
	}()
}

func (fm *glassFileManager) audioCDState(volume explorermedia.Volume) *explorerAudioCD {
	if cd := fm.media.audio[volume.Device]; cd != nil {
		return cd
	}
	ctx, cancel := context.WithTimeout(fm.media.ctx, 20*time.Second)
	cd := &explorerAudioCD{volume: volume, loading: true, cancelRead: cancel}
	fm.media.audio[volume.Device] = cd
	go func() {
		defer cancel()
		tracks, err := explorermedia.ReadTracks(ctx, volume)
		glib.IdleAdd(func() {
			if !fm.alive.Load() || fm.media.audio[volume.Device] != cd {
				return
			}
			cd.loading = false
			cd.tracks = tracks
			if err != nil {
				cd.err = err.Error()
			}
			if fm.current == volume.Device {
				fm.render()
			}
		})
	}()
	return cd
}

func (fm *glassFileManager) renderAudioCD(query string) {
	fm.title.SetText("Audio-CD")
	fm.gallery = false
	panel, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 8)
	panel.SetMarginStart(12)
	panel.SetMarginEnd(12)
	volume, found := fm.currentAudioVolume()
	switch {
	case !found:
		panel.PackStart(menuLabel("Keine Audio-CD mehr eingelegt.", "fm-muted"), false, false, 4)
		fm.status.SetText("Datenträger nicht verfügbar.")
	default:
		cd := fm.audioCDState(volume)
		switch {
		case cd.loading:
			panel.PackStart(menuLabel("Titel werden gelesen …", "fm-muted"), false, false, 4)
			fm.status.SetText("Die Audio-CD wird gelesen …")
		case cd.err != "" && len(cd.tracks) == 0:
			panel.PackStart(menuLabel(cd.err, "fm-muted"), false, false, 4)
			retry, _ := gtk.ButtonNewWithLabel("Titelliste erneut lesen")
			retry.Connect("clicked", func() {
				delete(fm.media.audio, volume.Device)
				fm.render()
			})
			panel.PackStart(retry, false, false, 2)
		default:
			action, _ := gtk.ButtonNewWithLabel("Alle Titel in temporären Ordner kopieren")
			menuClass(action, "fm-control")
			action.SetSensitive(!cd.exporting)
			action.Connect("clicked", func() { fm.exportAudioCD(cd) })
			panel.PackStart(action, false, false, 6)
			panel.PackStart(menuLabel("Als WAV-Dateien. Kopiere sie anschließend auf deinen USB-Stick.", "fm-muted"), false, false, 2)
			for _, track := range cd.tracks {
				title := fmt.Sprintf("Titel %02d   ·   %d:%02d", track.Number, track.Seconds/60, track.Seconds%60)
				if strings.Contains(strings.ToLower(title), strings.ToLower(query)) {
					row := menuLabel(title, "fm-card-title")
					row.SetXAlign(0)
					panel.PackStart(row, false, false, 3)
				}
			}
			if cd.err != "" {
				fm.status.SetText(cd.err)
			} else if cd.exporting {
				fm.status.SetText(cd.progress)
			} else {
				fm.status.SetText(fmt.Sprintf("%d Titel auf der Audio-CD", len(cd.tracks)))
			}
		}
		if volume.Data {
			// Mixed-mode/Extra CDs may also expose a separate data filesystem.
			files, _ := gtk.ButtonNewWithLabel("Datenteil der CD öffnen")
			files.Connect("clicked", func() { fm.openRemovableVolume(volume) })
			panel.PackStart(files, false, false, 2)
		}
	}
	scroll, _ := gtk.ScrolledWindowNew(nil, nil)
	scroll.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	scroll.Add(panel)
	fm.view = scroll
	fm.content.PackStart(scroll, true, true, 0)
	scroll.ShowAll()
}

func (fm *glassFileManager) exportAudioCD(cd *explorerAudioCD) {
	if cd.exporting {
		return
	}
	cd.exporting = true
	cd.err = ""
	cd.progress = "Audio-CD wird kopiert …"
	ctx, cancel := context.WithTimeout(fm.media.ctx, 90*time.Minute)
	cd.cancelExport = cancel
	fm.render()
	go func() {
		defer cancel()
		dir, err := explorermedia.Export(ctx, cd.volume, cd.tracks, func(done, total int) {
			glib.IdleAdd(func() {
				if !fm.alive.Load() {
					return
				}
				cd.progress = fmt.Sprintf("Audio-CD wird kopiert: %d von %d Titeln", done, total)
				if fm.current == cd.volume.Device && fm.media.audio[cd.volume.Device] == cd {
					fm.status.SetText(cd.progress)
				}
			})
		})
		glib.IdleAdd(func() {
			if !fm.alive.Load() {
				if dir != "" {
					_ = os.RemoveAll(dir)
				}
				return
			}
			cd.exporting = false
			cd.cancelExport = nil
			if err != nil {
				cd.err = "Kopieren fehlgeschlagen: " + err.Error()
				if fm.current == cd.volume.Device && fm.media.audio[cd.volume.Device] == cd {
					fm.render()
				} else {
					fm.status.SetText(cd.err)
				}
				return
			}
			fm.media.exportFolders[dir] = true
			fm.openTab(dir)
		})
	}()
}

func (cd *explorerAudioCD) stop() {
	cd.cancelRead()
	if cd.cancelExport != nil {
		cd.cancelExport()
	}
}

func (fm *glassFileManager) markRemovableSelection() {
	if fm.media == nil {
		return
	}
	for _, volume := range fm.media.volumes {
		button := fm.media.buttons[volume.Device]
		class, _ := button.GetStyleContext()
		mount := volume.MountPoint
		if fm.current == volume.Device || (mount != "" && (fm.current == mount || strings.HasPrefix(fm.current, mount+"/"))) {
			class.AddClass("fm-place-active")
		} else {
			class.RemoveClass("fm-place-active")
		}
	}
}
