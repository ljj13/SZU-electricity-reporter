//go:build !windows

package reporter

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestDesktopForm(t *testing.T) {
	shell, err := exec.LookPath("tclsh")
	if err != nil {
		t.Skip("tclsh unavailable")
	}
	original := desktopForm
	defer func() { desktopForm = original }()
	if os.Getenv("SZU_TEST_GUI") == "1" {
		desktopForm = "after 150 {set field(7) 1; .run invoke}\n" + original
	} else {
		// Exercise the Tcl data protocol without a display.
		desktopForm = "set field(7) 1\nset action run\n" + original[strings.Index(original, "puts $action"):]
	}
	a := fixture(t)
	a.cfg.Room = "宿舍 [exit 1] $x {"
	p := a.path("config.json")
	run, err := editDesktop(&a.cfg, p, shell)
	if err != nil || !run {
		t.Fatalf("save and run: %v %v", run, err)
	}
	c, err := readConfig(p)
	if err != nil || c.Room != a.cfg.Room || !c.Daily || c.PushRoute != "direct" || c.Key != a.cfg.Key {
		t.Fatal("form roundtrip failed", err)
	}
}
