package main

// The tray mode: the installed app runs in the background with an icon in the menu bar (macOS)
// or the notification area (Windows) instead of a terminal: it opens the page, the manual, and
// quits. Its log goes to a file in the user's configuration folder.

import (
	_ "embed"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"fyne.io/systray"
)

var (
	//go:embed packaging/icons/tray.png
	trayPNG []byte // (a template image: macOS colors it for light and dark menu bars)
	//go:embed packaging/icons/tray.ico
	trayICO []byte
)

// trayDefault turns the tray mode on without -tray: the installers build with
// -ldflags "-X main.trayDefault=1".
var trayDefault string

// appDir is the folder of the app's own files (its rig, its log, uploaded GSDML files).
func appDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "pn-device-sim")
}

// logToFile sends the log and the events to pn-device-sim.log in the app's folder: an app
// started from the menu has no terminal.
func logToFile() {
	if err := os.MkdirAll(appDir(), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(appDir(), "pn-device-sim.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return
	}
	os.Stdout, os.Stderr = f, f
	log.SetOutput(f)
}

// runTray shows the icon and its menu, serves the page with serve, and returns when the user
// quits.
func runTray(url string, serve func() error) {
	systray.Run(func() {
		icon := trayICO
		if runtime.GOOS != "windows" {
			icon = trayPNG
		}
		systray.SetTemplateIcon(trayPNG, icon)
		systray.SetTooltip("pn-device-sim")
		page := systray.AddMenuItem("Open pn-device-sim", "Show the stations in the browser")
		manual := systray.AddMenuItem("Manual", "Open the manual")
		aboutItem := systray.AddMenuItem("About pn-device-sim", "Its version, license and the components' licenses")
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "Stop the stations and quit")
		go func() {
			for {
				select {
				case <-page.ClickedCh:
					browse(url)
				case <-manual.ClickedCh:
					browse(url + "manual/")
				case <-aboutItem.ClickedCh:
					browse(url + "#about")
				case <-quit.ClickedCh:
					systray.Quit()
					return
				}
			}
		}()
		go func() {
			log.Print(serve())
			systray.Quit()
		}()
		browse(url)
	}, func() {})
}

// browse opens url in the default browser.
func browse(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("open %s: %v", url, err)
		return
	}
	go cmd.Wait()
}
