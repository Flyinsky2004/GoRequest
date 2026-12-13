// Command gorequest-desktop runs the GoRequest desktop app using MyGo's native
// UI (GPU-drawn Go widgets, no web page and no webview). All request and file
// logic lives in the shared pure Go core.
package main

import (
	"flag"
	"log"
	"time"

	"github.com/egoist/mygo"

	"gorequest/internal/desktop"
)

func main() {
	project := flag.String("project", "", "path to a project folder containing .gorequest/")
	flag.Parse()

	// The desktop manager owns the startup decision: an explicit -project path
	// wins, then the recorded last project (when restore is on), otherwise the
	// small welcome/project-chooser window. The working directory is never
	// probed implicitly, so a .gorequest folder here cannot override the last
	// project the user opened.
	mgr := desktop.NewManager(*project)

	mygo.App.WhenReady(func() {
		mgr.WireApp()
		mgr.Start()
	})
	runErr := mygo.App.Run()
	// The event loop has returned and windows are gone. Capture-history writes
	// already dispatched (including the auto-save from the last window's close)
	// get a bounded chance to finish; waiting is tracked by defer inside those
	// goroutines, not by a UI callback that can no longer run.
	mgr.WaitCaptureWrites(3 * time.Second)
	if runErr != nil {
		log.Fatal(runErr)
	}
}
