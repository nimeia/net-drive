package main

import (
	"embed"
	"flag"
	"io/fs"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend
var frontendAssets embed.FS

func main() {
	mountBinary := flag.String("mount-binary", "", "optional path to devmount-winfsp.exe")
	flag.Parse()

	assets, err := fs.Sub(frontendAssets, "frontend")
	if err != nil {
		panic(err)
	}
	app := NewDesktopApp(*mountBinary)
	err = wails.Run(&options.App{
		Title:            "Developer Mount",
		Width:            1280,
		Height:           800,
		MinWidth:         960,
		MinHeight:        720,
		Frameless:        true,
		DisableResize:    false,
		BackgroundColour: &options.RGBA{R: 7, G: 18, B: 31, A: 255},
		CSSDragProperty:  "--wails-draggable",
		CSSDragValue:     "drag",
		OnStartup:        app.Startup,
		OnShutdown:       app.Shutdown,
		AssetServer:      &assetserver.Options{Assets: assets},
		Bind:             []interface{}{app},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "com.nimeia.developer-mount",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				app.ShowWindow()
			},
		},
		Windows: &windows.Options{
			Theme:                             windows.Dark,
			DisableFramelessWindowDecorations: false,
			IsZoomControlEnabled:              false,
			DisablePinchZoom:                  true,
		},
	})
	if err != nil {
		showFatalError(err)
	}
}
