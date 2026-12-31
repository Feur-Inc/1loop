// SPDX-License-Identifier: MPL-2.0

package ui

// The desktop's test environments (internal/testenv): its projects' agents
// take turns on them. The strip above the composer shows what the open
// chat uses or waits for; environments_page.go is the settings page.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
	"1loop/internal/testenv"
)

// openEnvironments reads this computer's test environments and makes their
// line move, once the chats are loaded.
func (ui *desktopUI) openEnvironments() {
	if ui.statePath == "" { // the browser client has none of its own
		return
	}
	ui.environments = testenv.Open(filepath.Dir(ui.statePath))
	context.AfterFunc(ui.ctx, ui.environments.Close)
	ui.environments.Start(testenv.Host{
		Chats: func(ids []string) (out map[string]testenv.ChatState) {
			ui.onUI(ui.ctx, func() {
				out = map[string]testenv.ChatState{}
				for _, id := range ids {
					if chat := ui.chatByID(id); chat != nil {
						busy := chat.run != nil || slices.ContainsFunc(chat.tasks.Snapshot(), func(task agent.BackgroundTaskInfo) bool { return task.Running })
						out[id] = testenv.ChatState{Title: chat.Title, Project: ui.environmentProject(chat.Config), Busy: busy}
					}
				}
			})
			return out
		},
		Tell: func(id string, message testenv.Message) {
			fyne.Do(func() {
				chat := ui.chatByID(id)
				if chat == nil || ui.ctx.Err() != nil {
					return
				}
				told := agent.EnvironmentWake(message.Text)
				if message.Wake || chat.run != nil {
					ui.wake(chat, told)
					return
				}
				ui.viewOf(chat).addItem(chat, agent.ChatItem{Kind: "note", Text: agent.WakeSummary(told)})
				ui.save()
			})
		},
		Changed: func(chats []string) {
			fyne.Do(func() {
				if ui.ctx.Err() != nil {
					return
				}
				for _, id := range chats {
					if chat := ui.chatByID(id); chat != nil {
						ui.remote.metaChanged(chat)
						if view := ui.viewOf(chat); view.current == chat {
							view.renderEnvironments()
						}
					}
				}
				ui.environmentsChanged()
			})
		},
	})
}

// environmentProject is the key a chat's access is kept under: its project
// on its target, a worktree's being its project's.
func (ui *desktopUI) environmentProject(cfg agent.Config) string {
	if cfg.MachineID != "" {
		return projectEnvKey(sshTarget(cfg.MachineID), cfg.Workspace)
	}
	project := cfg.Workspace
	if owner := ui.worktrees[project]; owner != "" {
		project = owner
	}
	return projectEnvKey(localTarget, project)
}

// moveEnvironmentAccess follows a project of this computer renamed
// (destination) or deleted (""), with the projects under it.
func (ui *desktopUI) moveEnvironmentAccess(path, destination string) {
	prefix := localTarget.key() + " "
	ui.environments.MoveProjects(func(key string) string {
		project, ok := strings.CutPrefix(key, prefix)
		switch {
		case !ok || !remoteapi.ProjectWithin(path, project):
			return key
		case destination == "":
			return ""
		}
		return prefix + remoteapi.MovedProject(path, destination, project)
	})
}

// environmentStrip is what the open chat uses and waits for, above the
// composer: one row each, its time left ticking.
type environmentStrip struct {
	box   *fyne.Container
	rows  *fyne.Container
	drawn string // what the rows show, to draw them again only when it changes
	times []func(now time.Time)
	stop  func() // the clock's
}

func (ui *desktopUI) buildEnvironmentStrip() fyne.CanvasObject {
	rows := container.New(layout.NewCustomPaddedVBoxLayout(0))
	ui.environmentStrip = &environmentStrip{rows: rows, box: padded(0, 6, 0, 0, surface(padded(4, 4, 12, 6, rows), colSurface, colBorderSoft, 12, 0))}
	ui.environmentStrip.box.Hide()
	return ui.environmentStrip.box
}

// renderEnvironments draws the strip for the open chat, a server's too.
func (ui *desktopUI) renderEnvironments() {
	strip := ui.environmentStrip
	if strip == nil {
		return
	}
	var statuses []testenv.Status
	end := func(string) {}
	if remote := ui.server; remote != nil {
		statuses = remote.meta.Environments
		end = func(ticket string) { remote.action("/api/environments/end", map[string]string{"ticket": ticket}) }
	} else if ui.current != nil {
		statuses = ui.environments.Chat(ui.current.ID)
		end = func(ticket string) { _ = ui.environments.End(ticket) } // already over: the strip says so
	}
	drawn, _ := json.Marshal(statuses)
	if string(drawn) == strip.drawn || len(statuses) == 0 && strip.drawn == "" {
		return
	}
	strip.drawn = string(drawn)
	if strip.stop != nil {
		strip.stop()
		strip.stop = nil
	}
	strip.rows.RemoveAll()
	strip.times = nil
	if len(statuses) == 0 {
		strip.drawn = ""
		strip.box.Hide()
		return
	}
	for _, status := range statuses {
		strip.rows.Add(ui.environmentRow(status, end))
	}
	strip.tick(time.Now())
	strip.box.Show()
	strip.rows.Refresh()
	done := make(chan struct{})
	strip.stop = func() { close(done) }
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ui.ctx.Done():
				return
			case now := <-ticker.C:
				fyne.Do(func() { strip.tick(now) })
			}
		}
	}()
}

func (strip *environmentStrip) tick(now time.Time) {
	for _, tick := range strip.times {
		tick(now)
	}
}

// environmentRow is one environment of the strip: what it is, where the
// chat stands, and the button that gives it back.
func (ui *desktopUI) environmentRow(status testenv.Status, end func(ticket string)) fyne.CanvasObject {
	icon := canvas.NewImageFromResource(tinted(environmentIcon(status.Kind, status.System), colMuted))
	icon.SetMinSize(fyne.NewSquareSize(14))
	name := textLine(status.Name, 13, colText)
	name.TextStyle = fyne.TextStyle{Bold: true}
	detail := newFitLabel("", 12.5, colMuted)
	ink, action := colMuted, "Return"
	switch status.State {
	case testenv.Active:
		ink = colAdded
	case testenv.Waiting:
		ink, action = colAmber, "Leave"
	}
	state := tag(environmentState(status), toNRGBA(ink), toNRGBA(withAlpha(ink, 0.16)))
	ui.environmentStrip.times = append(ui.environmentStrip.times, func(now time.Time) {
		if text := environmentDetail(status, now); text != detail.text {
			detail.SetText(text)
		}
	})
	var button fyne.CanvasObject = layout.NewSpacer()
	if status.State != testenv.Cleaning {
		row := newRow(action, nil, styleChip, func() { end(status.Ticket) })
		row.size = 12.5
		button = row
	}
	return container.NewBorder(nil, nil, container.New(layout.NewCustomPaddedHBoxLayout(8), container.NewCenter(icon), container.NewCenter(name), container.NewCenter(state)), button, padded(0, 0, 6, 6, detail))
}

// environmentState is a ticket's state in a word or two.
func environmentState(status testenv.Status) string {
	switch status.State {
	case testenv.Waiting:
		return fmt.Sprintf("Waiting · #%d", max(1, status.Position))
	case testenv.Preparing:
		return "Getting ready"
	case testenv.Cleaning:
		return "Cleaning up"
	}
	return "In use"
}

// environmentDetail says the rest: the time left, or who is ahead and until
// when, then what the agent does there.
func environmentDetail(status testenv.Status, now time.Time) string {
	var parts []string
	switch status.State {
	case testenv.Active:
		parts = append(parts, environmentTime(time.UnixMilli(status.Until).Sub(now))+" left")
	case testenv.Waiting:
		if status.Ahead != "" {
			ahead := "Used by " + status.Ahead
			if status.AheadUntil > 0 {
				ahead += ", " + environmentTime(time.UnixMilli(status.AheadUntil).Sub(now)) + " left at most"
			}
			parts = append(parts, ahead)
		}
	}
	if status.Task != "" {
		parts = append(parts, status.Task)
	}
	return strings.Join(parts, " · ")
}

func environmentTime(left time.Duration) string {
	left = max(0, left).Round(time.Second)
	switch {
	case left >= time.Hour:
		return fmt.Sprintf("%d h %02d min", int(left.Hours()), int(left.Minutes())%60)
	case left >= time.Minute:
		return fmt.Sprintf("%d min", int(left.Minutes()))
	}
	return fmt.Sprintf("%d s", int(left.Seconds()))
}

func (server *remoteServer) environmentHandlers() map[string]http.HandlerFunc {
	return server.ui.environments.Handlers(func(path string) (key string, ok bool) {
		server.onUI(func() {
			key, ok = projectEnvKey(localTarget, path), slices.Contains(server.ui.projects, path)
		})
		return key, ok
	})
}
