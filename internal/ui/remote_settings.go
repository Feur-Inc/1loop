// SPDX-License-Identifier: MPL-2.0

package ui

// A server's settings pages that are neither its connections nor its
// extensions: its tool permissions, preferences and hooks, and its updates.
// The desktop shows them under Settings → Servers (settings_servers.go),
// the browser client as its own pages
// (settings_browser_js.go).

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	registry "1loop/internal/settings"
	"1loop/internal/update"
)

// settingsPage is the ID of one of the server's settings pages: under its
// group on the desktop, the page itself in the browser client, whose
// settings are its server's.
func (remote *remoteDesktop) settingsPage(name string) string {
	if remote.parent.home != "" {
		return name
	}
	return serverPageID(remote.client.address.URL, name)
}

// agentSettings is the server's Permissions & instructions: what its agent
// may do without asking, what it is told, and its automation.
func (remote *remoteDesktop) agentSettings(head serverHead) fyne.CanvasObject {
	return container.NewVBox(head(nil),
		card(remote.permissionRow()),
		sectionTitle(registry.GroupInstructions),
		remote.instructionCard(10),
		sectionTitle(registry.GroupAutomation),
		card(remote.maxSubchatsRow(), remote.hooksRow()))
}

// chatSettings is the server's Chats: this computer's same rows, but the
// import, which reads this computer's files.
func (remote *remoteDesktop) chatSettings(head serverHead) fyne.CanvasObject {
	wrapUp, summarise := container.NewStack(), container.NewStack()
	go func() {
		ctx, cancel := context.WithTimeout(remote.ctx, 15*time.Second)
		defer cancel()
		var state struct {
			Settings struct {
				WrapUp            *bool
				DynamicCompaction *bool // nil: a server from before the setting
			}
		}
		err := remote.client.json(ctx, "GET", "/api/state", nil, &state)
		fyne.Do(func() {
			fill := func(slot *fyne.Container, on *bool, path string) {
				switch {
				case err != nil:
					slot.Objects = []fyne.CanvasObject{textLine(err.Error(), 12, colMuted)}
				case on == nil:
					slot.Objects = []fyne.CanvasObject{textLine("Update the server first", 12, colMuted)}
				default:
					slot.Objects = []fyne.CanvasObject{newToggle(*on, func(on bool) {
						remote.action(path, map[string]bool{"enabled": on})
					})}
				}
				slot.Refresh()
			}
			fill(wrapUp, state.Settings.WrapUp, "/api/wrap-up")
			fill(summarise, state.Settings.DynamicCompaction, "/api/dynamic-compaction")
		})
	}()
	return container.NewVBox(head(nil), card(
		settingOf(registry.KeyWrapUp, registryText(registry.KeyWrapUp), wrapUp),
		settingOf(registry.KeyDynamicCompaction, registryText(registry.KeyDynamicCompaction), summarise),
		remote.namingSetting()))
}

// maxSubchatsRow edits the server's maximum concurrent subchats (#649).
func (remote *remoteDesktop) maxSubchatsRow() fyne.CanvasObject {
	ui := remote.parent
	slot := container.NewStack(textLine("Loading…", 12.5, colMuted))
	go func() {
		ctx, cancel := context.WithTimeout(remote.ctx, 15*time.Second)
		defer cancel()
		var state struct {
			Settings struct {
				MaxSubchats        int `json:"maxSubchats"`
				DefaultMaxSubchats int `json:"defaultMaxSubchats"`
			}
		}
		err := remote.client.json(ctx, "GET", "/api/state", nil, &state)
		fyne.Do(func() {
			if err != nil {
				slot.Objects = []fyne.CanvasObject{textLine(err.Error(), 12, colMuted)}
				slot.Refresh()
				return
			}
			def := state.Settings.DefaultMaxSubchats
			if def <= 0 {
				def = agent.MaxRunningSubchats
			}
			autoLabel := fmt.Sprintf("Auto (%d)", def)
			options := make([]string, 0, agent.MaxSubchatsSettingLimit+1)
			values := make([]int, 0, agent.MaxSubchatsSettingLimit+1)
			options = append(options, autoLabel)
			values = append(values, 0)
			for n := 1; n <= agent.MaxSubchatsSettingLimit; n++ {
				options = append(options, strconv.Itoa(n))
				values = append(values, n)
			}
			picker := newPicker(ui.window, "Subchats at once", styleField, nil)
			picker.Options = options
			picker.SetSelected(autoLabel)
			for i, v := range values {
				if v == state.Settings.MaxSubchats {
					picker.SetSelected(options[i])
					break
				}
			}
			picker.onChanged = func(label string) {
				for i, option := range options {
					if label == option {
						remote.action("/api/max-subchats", map[string]int{"maxSubchats": values[i]})
						return
					}
				}
			}
			slot.Objects = []fyne.CanvasObject{sized(160, picker.row)}
			slot.Refresh()
		})
	}()
	return settingOf("server.max_subchats", registryText("server.max_subchats"),
		slot)
}

// permissionRow is the server's Tool permissions.
func (remote *remoteDesktop) permissionRow() fyne.CanvasObject {
	ui := remote.parent
	mode := newPicker(ui.window, "Tool permissions", styleField, nil)
	mode.Options = []string{"Approval required", "YOLO mode"}
	modes := []string{"approval", "yolo"}
	if remote.autoMode {
		mode.Options, modes = append(mode.Options, "Auto mode"), append(modes, "auto")
	}
	mode.SetSelected(mode.Options[0])
	for i, name := range modes {
		if remote.approvalMode == name {
			mode.SetSelected(mode.Options[i])
		}
	}
	choose := func(label string) {
		for i, option := range mode.Options {
			if label == option {
				remote.approvalMode = modes[i]
				remote.action("/api/approval-mode", map[string]string{"mode": modes[i]})
			}
		}
		ui.updateApprovalControl()
	}
	about := plainFlow(permissionText(remote.approvalMode), 12.5, colMuted)
	mode.onChanged = func(label string) {
		choose(label)
		about.setSpans([]span{{text: permissionText(remote.approvalMode)}})
	}
	setting, _ := registry.Lookup(registry.KeyApprovalMode)
	return settingRowTitled(container.New(layout.NewCustomPaddedVBoxLayout(3), plainFlow(setting.Title, 14, colText), about), "", sized(200, mode.row))
}

// hooksRow edits the server's hooks.
func (remote *remoteDesktop) hooksRow() fyne.CanvasObject {
	return settingOf("advanced.hooks", registryText("advanced.hooks"),
		newRow("Edit", nil, styleOutline, remote.editHooks))
}

// instructionCard edits the server's instructions and memory switch, once
// the server said them.
func (remote *remoteDesktop) instructionCard(rows int) fyne.CanvasObject {
	entry := widget.NewMultiLineEntry()
	entry.Wrapping = fyne.TextWrapWord
	entry.SetMinRowsVisible(rows)
	entry.SetPlaceHolder("Language, tone, coding conventions, level of detail…")
	entry.Disable() // until the server's text is in
	memory := container.NewStack()
	setting, _ := registry.Lookup("agent.preferences")
	rowsCard := card(settingStack(setting.Title, setting.Description, entry),
		settingOf(registry.KeyMemory, registryText(registry.KeyMemory), memory))
	go func() {
		ctx, cancel := context.WithTimeout(remote.ctx, 15*time.Second)
		defer cancel()
		var state struct {
			Settings struct {
				UserPreferences string
				Memory          bool
			}
		}
		err := remote.client.json(ctx, "GET", "/api/state", nil, &state)
		fyne.Do(func() {
			if err != nil {
				entry.SetPlaceHolder(err.Error())
				return
			}
			entry.SetText(state.Settings.UserPreferences)
			entry.Enable()
			var save *time.Timer
			entry.OnChanged = func(text string) {
				if save != nil {
					save.Stop()
				}
				save = time.AfterFunc(700*time.Millisecond, func() {
					remote.action("/api/preferences", map[string]string{"userPreferences": text})
				})
			}
			memory.Objects = []fyne.CanvasObject{newToggle(state.Settings.Memory, func(on bool) {
				remote.action("/api/memory", map[string]bool{"enabled": on})
			})}
			memory.Refresh()
		})
	}()
	return rowsCard
}

// updateSettings is the server's version, and its update. In the browser
// client, the page comes from the server, so it updates with it.
func (remote *remoteDesktop) updateSettings(head serverHead) fyne.CanvasObject {
	status := widget.NewLabel("Checking the server's version…")
	status.Wrapping = fyne.TextWrapWord
	notes := newMarkdownView("")
	install := newRow("Update the server", nil, stylePrimary, func() {
		remote.updateServer()
		status.SetText("Downloading its update; this page reconnects when done.")
	})
	install.Hide()
	check := newRow("Check now", nil, styleOutline, nil)
	check.onTap = func() {
		status.SetText("Checking the server's version…")
		go func() {
			ctx, cancel := context.WithTimeout(remote.ctx, 40*time.Second)
			defer cancel()
			var state update.Status
			err := remote.client.json(ctx, "GET", "/api/update", nil, &state)
			fyne.Do(func() {
				text := "The server runs 1loop " + state.Current + "."
				switch {
				case err != nil:
					text = "The server could not say: " + err.Error()
				case state.Available:
					text += " Version " + state.Latest + " is available."
				case state.Latest != "":
					text += " It is up to date."
				}
				if err == nil && state.Problem != "" {
					text += "\n" + state.Problem
				}
				status.SetText(text)
				notes.ParseMarkdown(state.Notes)
				if err == nil && state.Available && state.CanUpdate {
					install.Show()
				} else {
					install.Hide()
				}
			})
		}()
	}
	check.onTap()
	return container.NewVBox(
		head(nil),
		card(settingStack("Version and updates", "",
			container.NewVBox(padded(-8, -4, -8, 0, status), container.NewHBox(check, install)))),
		notes.box,
	)
}
