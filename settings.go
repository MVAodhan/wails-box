package main

import (
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// setupMenu builds the application menu. On macOS the first submenu is the
// app menu, so Settings… lives there with the conventional ⌘, shortcut;
// other platforms get it in a File menu, and windows opt into the app menu
// via UseApplicationMenu.
func setupMenu(app *application.App) {
	menu := app.NewMenu()

	if runtime.GOOS == "darwin" {
		appMenu := menu.AddSubmenu("box_create")
		appMenu.Add("Settings…").SetAccelerator("CmdOrCtrl+,").OnClick(func(ctx *application.Context) {
			openSettings(app)
		})
		appMenu.AddSeparator()
		appMenu.Add("Quit box_create").SetAccelerator("CmdOrCtrl+q").OnClick(func(ctx *application.Context) {
			app.Quit()
		})
	} else {
		fileMenu := menu.AddSubmenu("File")
		fileMenu.Add("Settings…").SetAccelerator("CmdOrCtrl+,").OnClick(func(ctx *application.Context) {
			openSettings(app)
		})
		fileMenu.AddSeparator()
		fileMenu.Add("Quit").OnClick(func(ctx *application.Context) {
			app.Quit()
		})
	}

	menu.AddRole(application.EditMenu)
	menu.AddRole(application.WindowMenu)

	app.Menu.Set(menu)
}

// openSettings shows the settings window, creating it on first use. The
// window is looked up by name so reopening after a close works (Close
// destroys the window in v3).
func openSettings(app *application.App) {
	if win, ok := app.Window.GetByName("settings"); ok {
		win.Show()
		win.Focus()
		return
	}

	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:               "settings",
		Title:              "Settings",
		Width:              520,
		Height:             320,
		URL:                "/settings.html",
		UseApplicationMenu: true,
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 50,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		BackgroundColour: application.NewRGB(6, 7, 15),
	})
}
