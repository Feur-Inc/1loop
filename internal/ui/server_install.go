// SPDX-License-Identifier: MPL-2.0

package ui

// Install Chromium and Install Claude Code on a server without them (the
// slim Docker image, issue #406), on the server's Installs page (Settings →
// Servers) and in the browser client's Settings → Devices & servers. The server downloads them
// into its data folder (internal/server/install.go); this page starts the
// install and follows it in /api/state.

import (
	"context"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
)

// serverInstall is /api/state's part about what the server can install.
type serverInstall struct {
	Browser    *bool // nil: a server from before #406, which always has it
	OwnBrowser *bool // its own, not lent by a client (nil: from before lending)
	ClaudeCode *bool
	Installs   map[string]struct {
		Running     bool
		Text, Error string
	}
}

// installRows are the server's Chromium and Claude Code, each with its
// Install button while it lacks them, in a card under a title. They stay
// hidden until the server says it lacks one; on a page of their own (full),
// both are always there, installed or not.
func (remote *remoteDesktop) installRows(full bool) fyne.CanvasObject {
	type item struct {
		what, title, detail, button string
		has                         func(serverInstall) *bool
		status                      *flowText
		install                     *tapRow
		row                         fyne.CanvasObject
	}
	items := []*item{
		{what: "chromium", title: "Chromium", button: "Install Chromium",
			detail: "For Browser Use: about 200 MB in its data folder, no admin.",
			has: func(state serverInstall) *bool {
				if state.OwnBrowser != nil {
					return state.OwnBrowser // a browser a client lends does not make it installed
				}
				return state.Browser
			}},
		{what: "claude-code", title: "Claude Code", button: "Install Claude Code",
			detail: "For Claude Code connections. Downloads the claude command.",
			has:    func(state serverInstall) *bool { return state.ClaudeCode }},
	}
	if browserClient {
		items[0].detail += " Or use the 1loop desktop app on a computer paired with this server: it can lend the server that computer's browser (in its Settings, the server's Installs page). This browser page cannot."
	} else {
		items[0].detail += " Or let the server use this computer's browser, below."
	}
	box := container.NewVBox()
	if full {
		box.Add(card(settingRow("Checking what the server has…", "", nil)))
	} else {
		box.Hide()
	}
	var refresh func()
	for _, entry := range items {
		entry.status = plainFlow("", 12.5, colMuted)
		entry.install = newRow(entry.button, nil, stylePrimary, nil)
		entry.install.onTap = func() {
			entry.install.Disable()
			setFlow(entry.status, "Starting…")
			go func() {
				ctx, cancel := context.WithTimeout(remote.ctx, 30*time.Second)
				defer cancel()
				err := remote.client.json(ctx, "POST", "/api/install/"+entry.what, nil, nil)
				fyne.Do(func() {
					if err != nil {
						setFlow(entry.status, err.Error())
						entry.install.Enable()
						return
					}
					refresh()
				})
			}()
		}
		entry.row = settingStack(entry.title, entry.detail, container.NewVBox(entry.status, container.NewHBox(entry.install)))
	}
	following := false
	refresh = func() {
		go func() {
			ctx, cancel := context.WithTimeout(remote.ctx, 15*time.Second)
			defer cancel()
			var state serverInstall
			err := remote.client.json(ctx, "GET", "/api/state", nil, &state)
			fyne.Do(func() {
				if err != nil {
					if full {
						box.Objects = []fyne.CanvasObject{card(settingRow("The server cannot say", err.Error(), nil))}
						box.Refresh()
					}
					return
				}
				box.Objects = nil
				running := false
				var rows []fyne.CanvasObject
				for _, entry := range items {
					has := entry.has(state)
					job := state.Installs[entry.what]
					switch {
					case job.Running:
						running = true
						entry.install.Disable()
						entry.install.SetText("Installing…")
						setFlow(entry.status, job.Text)
					case has == nil || *has:
						if full || job.Error == "" && hasKey(state.Installs, entry.what) { // installed from here: say so once
							setFlow(entry.status, entry.title+" is installed on the server.")
							entry.install.Hide()
							rows = append(rows, entry.row)
						}
						continue
					default:
						entry.install.Enable()
						entry.install.SetText(entry.button)
						entry.install.Show()
						text := "Not installed on the server."
						if job.Error != "" {
							text = "The install failed: " + job.Error
							entry.install.SetText("Try again")
						}
						setFlow(entry.status, text)
					}
					rows = append(rows, entry.row)
				}
				if len(rows) == 0 {
					box.Hide()
					return
				}
				box.Objects = []fyne.CanvasObject{card(rows...)}
				if !full {
					box.Objects = []fyne.CanvasObject{sectionTitle("On the server"), card(rows...)}
				}
				box.Show()
				box.Refresh()
				if running && !following {
					following = true
					time.AfterFunc(time.Second, func() {
						fyne.Do(func() {
							following = false
							refresh()
						})
					})
				}
			})
		}()
	}
	refresh()
	return box
}

func hasKey[V any](values map[string]V, key string) bool {
	_, ok := values[key]
	return ok
}
