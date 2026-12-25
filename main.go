package main

import (
	"log"

	"github.com/egoist/mygo"

	// The automation plugin lets mygo-automation drive the app for tests.
	// Release builds (mygo build without -debug) compile it to a no-op.
	_ "github.com/egoist/mygo/plugins/automation"
)

func main() {
	mcpSvc := newMcp()
	mygo.Bind(mcpSvc)

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "MCP Client Monitor",
			Width:           1280,
			Height:          800,
			MinWidth:        800,
			MinHeight:       500,
			BackgroundColor: "#101216", // the page's --bg in src/style.css (always dark)
			// Opens where the user left it last time.
			StateKey: "main",
			// The frontend: devUrl during `mygo dev`, frontendDist
			// embedded by `mygo build` otherwise (see mygo.config.ts).
			URL: "/",
		})
		mcpSvc.window = win
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
