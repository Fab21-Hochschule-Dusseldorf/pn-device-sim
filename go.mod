module github.com/Fab21-Hochschule-Dusseldorf/pn-device-sim

replace github.com/otfabric/go-profinet => github.com/Fab21-Hochschule-Dusseldorf/go-profinet v0.21.1-pnsim.2

go 1.26

require (
	fyne.io/systray v1.12.2
	github.com/otfabric/go-profinet v0.21.0
	golang.org/x/sys v0.15.0
)

require github.com/godbus/dbus/v5 v5.1.0 // indirect
