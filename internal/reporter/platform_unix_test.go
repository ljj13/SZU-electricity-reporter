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
		desktopForm = strings.Replace(original, "vwait action", "after idle {set field(7) 1; .run invoke}\nvwait action", 1)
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

func TestCancelDoesNotCreateConfig(t *testing.T) {
	shell, err := exec.LookPath("tclsh")
	if err != nil {
		t.Skip("tclsh unavailable")
	}
	original := desktopForm
	defer func() { desktopForm = original }()
	desktopForm = "exit 0\n"
	a := fixture(t)
	p := a.path("config.json")
	if run, err := editDesktop(&a.cfg, p, shell); run || err != errCancelled {
		t.Fatal(run, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
