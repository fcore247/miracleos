package main

import (
	"os"
	"runtime"
	"testing"

	"github.com/gotk3/gotk3/gtk"
)

func TestOverdueUpdatePopupGTK(t *testing.T) {
	if os.Getenv("MIRACLEOS_GTK_UPDATE_TEST") != "1" {
		t.Skip("run with MIRACLEOS_GTK_UPDATE_TEST=1 under a GTK display")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	args := []string{"miracleos-update-test"}
	if err := gtk.InitCheck(&args); err != nil {
		t.Fatal(err)
	}
	dialog := showOverdueUpdate("Testversion")
	if !dialog.GetVisible() {
		t.Fatal("dialog was not displayed")
	}
	for id, expected := range map[gtk.ResponseType]string{
		gtk.RESPONSE_CLOSE:  "Schließen",
		gtk.RESPONSE_ACCEPT: "Updates öffnen",
	} {
		widget, err := dialog.GetWidgetForResponse(id)
		if err != nil {
			t.Fatal(err)
		}
		button, ok := widget.(*gtk.Button)
		if !ok {
			t.Fatalf("response %d is not a button", id)
		}
		if title, err := button.GetLabel(); err != nil || title != expected {
			t.Fatalf("response %d: label %q, err=%v, expected %q", id, title, err, expected)
		}
	}
	closed := false
	dialog.Connect("destroy", func() { closed = true })
	dialog.Response(gtk.RESPONSE_CLOSE)
	if !closed {
		t.Fatal("the dismiss action did not close the popup")
	}
}
