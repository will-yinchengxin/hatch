package app

import (
	"context"
	"io/fs"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Run starts the Wails window with the embedded frontend assets and binds the
// App object (exposed to JS as window.go.app.App.*). Window options live here
// so main.go only has to embed the frontend bundle (web/dist) and call Run.
func Run(assets fs.FS) error {
	app := NewApp()
	app.startupPending = true
	// A custom menu replaces the macOS defaults, including the Edit shortcuts.
	appMenu := menu.NewMenuFromItems(menu.AppMenu(), menu.EditMenu(), menu.WindowMenu())
	appMenu.AddSubmenu("帮助").AddText("加入 Hatch Discord 社区", nil, func(*menu.CallbackData) {
		if ctx := app.runtimeContext(); ctx != nil && ctx.Err() == nil {
			wailsRuntime.BrowserOpenURL(ctx, "https://discord.gg/gyRUaqYTyt")
		}
	})
	guard := &closeGuard{emit: wailsRuntime.EventsEmit}
	const readyEvent, replyEvent = "app:close-guard-ready", "app:close-guard-reply"
	return wails.Run(&options.App{
		Title:         "Hatch",
		Menu:          appMenu,
		Width:         1180,
		Height:        800,
		MinWidth:      900,
		MinHeight:     640,
		DisableResize: false,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 246, G: 240, B: 232, A: 255},
		OnStartup: func(ctx context.Context) {
			wailsRuntime.EventsOff(ctx, readyEvent, replyEvent)
			wailsRuntime.EventsOn(ctx, readyEvent, guard.setReady)
			wailsRuntime.EventsOn(ctx, replyEvent, func(data ...any) { guard.reply(app, data...) })
			app.startup(ctx)
		},
		OnBeforeClose: func(ctx context.Context) bool {
			return guard.beforeClose(ctx, app)
		},
		OnShutdown: func(ctx context.Context) {
			wailsRuntime.EventsOff(ctx, readyEvent, replyEvent)
			app.shutdown(ctx)
		},
		Bind: []interface{}{
			app,
		},
		Mac: &mac.Options{
			Preferences: &mac.Preferences{
				FullscreenEnabled: mac.Enabled,
			},
			DisableZoom: false,
		},
	})
}
