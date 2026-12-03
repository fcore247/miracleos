package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MiracleOS-Team/desktop/internal/explorermedia"
	"github.com/gotk3/gotk3/gdk"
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
	progress     explorermedia.ExportProgress
	canceling    bool
	result       string
	view         *cdCopyView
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
	panel, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 12)
	menuClass(panel, "cd-pane")
	if readSystemPreferences().Dark {
		menuClass(panel, "cd-dark")
	}
	panel.SetMarginStart(8)
	panel.SetMarginEnd(12)
	panel.SetMarginTop(4)
	panel.SetMarginBottom(8)

	volume, found := fm.currentAudioVolume()
	if !found {
		panel.PackStart(cdNote("Keine Audio-CD mehr eingelegt."), false, false, 4)
		fm.status.SetText("Datenträger nicht verfügbar.")
	} else {
		cd := fm.audioCDState(volume)
		panel.PackStart(cdHeader(cd), false, false, 0)
		switch {
		case cd.loading:
			panel.PackStart(cdNote("Die Titelliste wird vom Laufwerk gelesen …"), false, false, 0)
			fm.status.SetText("Die Audio-CD wird gelesen …")
		case cd.err != "" && len(cd.tracks) == 0:
			panel.PackStart(cdNote(cd.err), false, false, 0)
			retry := cdButton("Titelliste erneut lesen", "view-refresh-symbolic", "cd-secondary", func() {
				delete(fm.media.audio, volume.Device)
				fm.render()
			})
			panel.PackStart(retry, false, false, 0)
		default:
			view := &cdCopyView{rows: map[int]cdTrackRow{}}
			cd.view = view
			panel.Connect("destroy", func() {
				if cd.view == view {
					cd.view = nil
				}
			})
			action, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 8)
			view.copy = cdButton("Alle Titel kopieren", "document-save-symbolic", "cd-primary", func() { fm.exportAudioCD(cd) })
			view.copy.SetTooltipText("Alle Titel als WAV exportieren und den Ordner öffnen")
			action.PackStart(view.copy, false, false, 0)
			view.cancel = cdButton("Abbrechen", "process-stop-symbolic", "cd-secondary", func() {
				if cd.cancelExport != nil && !cd.canceling {
					cd.canceling = true
					cd.cancelExport()
					fm.updateCDCopyView(cd)
				}
			})
			action.PackStart(view.cancel, false, false, 0)
			panel.PackStart(action, false, false, 0)

			hint := cdNote("MiracleOS öffnet danach den WAV-Ordner. Von dort kannst du die Dateien auf deinen USB-Stick ziehen.")
			panel.PackStart(hint, false, false, 0)
			view.progress, _ = gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 7)
			menuClass(view.progress, "cd-progress-card")
			labels, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 12)
			view.current = menuLabel("", "cd-progress-title")
			view.current.SetLineWrap(true)
			view.count = menuLabel("", "cd-progress-count")
			labels.PackStart(view.current, true, true, 0)
			labels.PackEnd(view.count, false, false, 0)
			view.progress.PackStart(labels, false, false, 0)
			view.bar, _ = gtk.ProgressBarNew()
			view.bar.SetShowText(false)
			view.progress.PackStart(view.bar, false, false, 0)
			view.detail = cdNote("")
			view.progress.PackStart(view.detail, false, false, 0)
			panel.PackStart(view.progress, false, false, 0)

			heading, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 12)
			menuClass(heading, "cd-track-header")
			heading.PackStart(menuLabel("TITEL", "cd-overline"), true, true, 0)
			heading.PackEnd(menuLabel("DAUER", "cd-overline"), false, false, 0)
			panel.PackStart(heading, false, false, 0)

			query = strings.ToLower(strings.TrimSpace(query))
			for idx, track := range cd.tracks {
				title := fmt.Sprintf("Titel %02d", track.Number)
				duration := fmt.Sprintf("%d:%02d", track.Seconds/60, track.Seconds%60)
				if !strings.Contains(strings.ToLower(title+"   ·   "+duration), query) {
					continue
				}
				row, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 12)
				menuClass(row, "cd-track")
				index := menuLabel(fmt.Sprintf("%02d", track.Number), "cd-track-number")
				index.SetXAlign(.5)
				row.PackStart(index, false, false, 0)
				row.PackStart(menuLabel(title, "cd-track-name"), true, true, 0)
				state := menuLabel("", "cd-track-state")
				row.PackEnd(menuLabel(duration, "cd-duration"), false, false, 0)
				row.PackEnd(state, false, false, 0)
				panel.PackStart(row, false, false, 0)
				view.rows[track.Number] = cdTrackRow{row, state, idx}
			}
			if len(view.rows) == 0 {
				panel.PackStart(cdNote("Keine passenden Titel gefunden."), false, false, 0)
			}
		}
		if volume.Data {
			// Mixed-mode/Extra CDs may also expose a separate data filesystem.
			files := cdButton("Datenteil der CD öffnen", "folder-open-symbolic", "cd-secondary", func() { fm.openRemovableVolume(volume) })
			panel.PackStart(files, false, false, 0)
		}
	}
	scroll, _ := gtk.ScrolledWindowNew(nil, nil)
	scroll.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	scroll.Add(panel)
	if screen, err := gdk.ScreenGetDefault(); err == nil {
		if provider, err := gtk.CssProviderNew(); err == nil && provider.LoadFromData(explorerCDCSS) == nil {
			gtk.AddProviderForScreen(screen, provider, gtk.STYLE_PROVIDER_PRIORITY_USER+2)
			scroll.Connect("destroy", func() { gtk.RemoveProviderForScreen(screen, provider) })
		}
	}
	fm.view = scroll
	fm.content.PackStart(scroll, true, true, 0)
	scroll.ShowAll()
	if found {
		if cd := fm.media.audio[volume.Device]; cd != nil && cd.view != nil {
			fm.updateCDCopyView(cd)
		}
	}
}

type cdTrackRow struct {
	row   *gtk.Box
	state *gtk.Label
	index int
}

type cdCopyView struct {
	copy, cancel           *gtk.Button
	progress               *gtk.Box
	current, count, detail *gtk.Label
	bar                    *gtk.ProgressBar
	rows                   map[int]cdTrackRow
}

func cdHeader(cd *explorerAudioCD) *gtk.Box {
	hero, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 14)
	menuClass(hero, "cd-hero")
	disc := fmIcon("media-optical-symbolic", gtk.ICON_SIZE_DIALOG)
	disc.SetPixelSize(34)
	menuClass(disc, "cd-disc")
	hero.PackStart(disc, false, false, 0)
	text, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 4)
	text.PackStart(menuLabel("OPTISCHES LAUFWERK", "cd-overline"), false, false, 0)
	text.PackStart(menuLabel("Audio-CD", "cd-hero-title"), false, false, 0)
	summary := "Titelliste wird gelesen"
	if len(cd.tracks) > 0 {
		seconds := 0
		for _, track := range cd.tracks {
			seconds += track.Seconds
		}
		summary = fmt.Sprintf("%d Titel  ·  %d:%02d Gesamtdauer  ·  WAV-Export", len(cd.tracks), seconds/60, seconds%60)
	} else if !cd.loading {
		summary = "Titelliste ist momentan nicht verfügbar"
	}
	text.PackStart(cdNote(summary), false, false, 0)
	hero.PackStart(text, true, true, 0)
	return hero
}

func cdButton(title, icon, class string, action func()) *gtk.Button {
	button, _ := gtk.ButtonNew()
	menuClass(button, class)
	button.SetHAlign(gtk.ALIGN_START)
	// GtkButton keeps its native label and accessible name even with an icon.
	button.SetLabel(title)
	button.SetImage(fmIcon(icon, gtk.ICON_SIZE_MENU))
	button.SetAlwaysShowImage(true)
	button.Connect("clicked", action)
	return button
}

func cdNote(text string) *gtk.Label {
	label := menuLabel(text, "cd-note")
	label.SetLineWrap(true)
	label.SetMaxWidthChars(60)
	return label
}

func (fm *glassFileManager) updateCDCopyView(cd *explorerAudioCD) {
	view := cd.view
	if view == nil {
		return
	}
	view.copy.SetSensitive(!cd.exporting)
	view.cancel.SetVisible(cd.exporting)
	view.cancel.SetSensitive(!cd.canceling)
	view.progress.SetVisible(cd.exporting || cd.err != "" || cd.result != "")
	p := cd.progress
	view.bar.SetVisible(cd.exporting && p.Total > 0)
	for n, r := range view.rows {
		style, _ := r.row.GetStyleContext()
		style.RemoveClass("cd-track-current")
		r.state.SetText("")
		if cd.exporting && n == p.TrackNumber {
			style.AddClass("cd-track-current")
			r.state.SetText("Wird kopiert")
		} else if (cd.exporting || cd.result == "Alle Titel wurden kopiert.") && r.index < p.Completed {
			r.state.SetText("Fertig")
		}
	}
	switch {
	case cd.exporting:
		title, count, detail := "Audio-CD wird geprüft …", "", "Der Export startet, sobald die Titelliste geprüft wurde."
		if p.Total > 0 {
			view.bar.SetFraction(float64(p.Completed) / float64(p.Total))
			if p.TrackNumber > 0 {
				title = fmt.Sprintf("Titel %02d wird kopiert", p.TrackNumber)
				count = fmt.Sprintf("%d von %d", p.Completed+1, p.Total)
			} else {
				title = "WAV-Ordner wird geöffnet …"
			}
			detail = fmt.Sprintf("%d von %d WAV-Dateien fertig", p.Completed, p.Total)
		}
		if cd.canceling {
			title = "Kopieren wird abgebrochen …"
		}
		view.current.SetText(title)
		view.count.SetText(count)
		view.detail.SetText(detail)
		fm.status.SetText(title)
	case cd.err != "":
		view.current.SetText("Kopieren fehlgeschlagen")
		view.count.SetText("")
		view.detail.SetText(cd.err)
		fm.status.SetText(cd.err)
	case cd.result != "":
		view.current.SetText(cd.result)
		view.count.SetText("")
		if cd.result == "Alle Titel wurden kopiert." {
			view.detail.SetText("Den WAV-Ordner findest du im neuen Explorer-Tab.")
		} else {
			view.detail.SetText("Unvollständige Dateien wurden nicht behalten.")
		}
		fm.status.SetText(cd.result)
	default:
		if len(cd.tracks) == 1 {
			fm.status.SetText("1 Titel auf der Audio-CD")
		} else {
			fm.status.SetText(fmt.Sprintf("%d Titel auf der Audio-CD", len(cd.tracks)))
		}
	}
}

func (fm *glassFileManager) exportAudioCD(cd *explorerAudioCD) {
	if cd.exporting {
		return
	}
	cd.exporting = true
	cd.canceling = false
	cd.err, cd.result = "", ""
	cd.progress = explorermedia.ExportProgress{}
	ctx, cancel := context.WithTimeout(fm.media.ctx, 90*time.Minute)
	cd.cancelExport = cancel
	fm.updateCDCopyView(cd)
	go func() {
		defer cancel()
		dir, err := explorermedia.Export(ctx, cd.volume, cd.tracks, func(progress explorermedia.ExportProgress) {
			glib.IdleAdd(func() {
				if !fm.alive.Load() || fm.media.audio[cd.volume.Device] != cd || !cd.exporting {
					return
				}
				cd.progress = progress
				if fm.current == cd.volume.Device {
					fm.updateCDCopyView(cd)
				}
			})
		})
		contextErr := ctx.Err()
		glib.IdleAdd(func() {
			if !fm.alive.Load() || fm.media.audio[cd.volume.Device] != cd {
				if dir != "" {
					_ = os.RemoveAll(dir)
				}
				return
			}
			userCanceled := cd.canceling
			cd.exporting = false
			cd.cancelExport = nil
			cd.canceling = false
			if err != nil || userCanceled {
				if dir != "" {
					_ = os.RemoveAll(dir)
				}
				switch {
				case userCanceled || errors.Is(contextErr, context.Canceled):
					cd.result = "Kopieren abgebrochen."
				case errors.Is(contextErr, context.DeadlineExceeded):
					cd.err = "Das Laufwerk hat zu lange nicht geantwortet."
				default:
					cd.err = err.Error()
				}
				if fm.current == cd.volume.Device {
					fm.updateCDCopyView(cd)
				}
				return
			}
			cd.progress = explorermedia.ExportProgress{Completed: len(cd.tracks), Total: len(cd.tracks)}
			cd.result = "Alle Titel wurden kopiert."
			fm.media.exportFolders[dir] = true
			fm.openTab(dir)
		})
	}()
}

const explorerCDCSS = `
.cd-pane { color: #382437; }
.cd-pane.cd-dark { color: #f5e8f4; }
.cd-pane .cd-hero { padding: 14px; border-radius: 15px; border: 1px solid #e1bfdc; background: linear-gradient(135deg,#fff5fc,#f1d8f0); }
.cd-pane.cd-dark .cd-hero { border-color: #675066; background: linear-gradient(135deg,#3b293e,#4b3047); }
.cd-pane .cd-disc { color: #6b3371; background: #e9ccec; padding: 10px; border-radius: 14px; }
.cd-pane.cd-dark .cd-disc { color: #ffdbf4; background: #694467; }
.cd-pane .cd-overline { font-size: 10px; letter-spacing: 1px; font-weight: bold; color: #77516e; }
.cd-pane .cd-hero-title { font-size: 23px; font-weight: bold; }
.cd-pane .cd-note { color: #674d64; font-size: 11px; }
.cd-pane.cd-dark .cd-overline, .cd-pane.cd-dark .cd-note { color: #e1c8df; }
.cd-pane button.cd-primary { padding: 9px 16px; border-radius: 12px; border: 1px solid #713062; color: #fff; font-size: 13px; font-weight: bold; background: linear-gradient(125deg,#853f7f,#67245f); box-shadow: 0 3px 8px alpha(#612555,.24); }
.cd-pane button.cd-primary:hover { background: linear-gradient(125deg,#96508e,#79316e); }
.cd-pane button.cd-primary:disabled { opacity: .58; box-shadow: none; }
.cd-pane button.cd-secondary { padding: 8px 11px; border-radius: 10px; border: 1px solid alpha(#8e5e86,.32); color: inherit; background: alpha(#fff,.50); font-weight: bold; }
.cd-pane.cd-dark button.cd-secondary { background: alpha(#fff,.10); }
.cd-pane button.cd-secondary:hover { border-color: #9d5a99; }
.cd-pane .cd-progress-card { padding: 10px 12px; border: 1px solid #d5afd2; border-radius: 12px; background: alpha(#fff,.55); }
.cd-pane.cd-dark .cd-progress-card { border-color: #775574; background: alpha(#fff,.10); }
.cd-pane .cd-progress-title, .cd-pane .cd-progress-count { font-weight: bold; }
.cd-pane progressbar trough { min-height: 7px; border: 0; border-radius: 4px; background: #e2cde2; }
.cd-pane progressbar progress { min-height: 7px; border: 0; border-radius: 4px; background: linear-gradient(90deg,#7b3475,#a358a1); }
.cd-pane .cd-track-header { padding: 1px 9px; }
.cd-pane .cd-track { padding: 6px 9px; border: 1px solid alpha(#a86e9c,.24); border-radius: 9px; background: alpha(#fff,.48); }
.cd-pane.cd-dark .cd-track { background: alpha(#fff,.08); }
.cd-pane .cd-track.cd-track-current { border-color: #b172ab; background: #f4dff2; }
.cd-pane.cd-dark .cd-track.cd-track-current { border-color: #c97cbc; background: #593452; }
.cd-pane .cd-track-number { font-weight: bold; min-width: 24px; padding: 4px 3px; border-radius: 6px; background: #ead4e9; color: #663766; }
.cd-pane.cd-dark .cd-track-number { background: #674265; color: #ffe4fa; }
.cd-pane .cd-track-name { font-weight: bold; }
.cd-pane .cd-track-state, .cd-pane .cd-duration { font-size: 11px; }
.cd-pane .cd-track-state { font-weight: bold; }
`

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
