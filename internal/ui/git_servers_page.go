// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/gitforge"
)

type gitForgeSource interface {
	status(ctx context.Context) (gitforge.Status, error)
	setEnabled(ctx context.Context, on bool) error
	saveServer(ctx context.Context, in gitforge.ServerInput) error
	toggleServer(ctx context.Context, id string, on bool) error
	deleteServer(ctx context.Context, id string) error
	testServer(ctx context.Context, id string) (string, error)
	where() string
	page() string
}

type localGitForge struct{}

func (localGitForge) where() string { return "this computer" }
func (localGitForge) page() string  { return "Git servers" }
func (localGitForge) status(context.Context) (gitforge.Status, error) {
	return gitforge.Default.Status(), nil
}
func (localGitForge) setEnabled(_ context.Context, on bool) error {
	return gitforge.Default.SetEnabled(on)
}
func (localGitForge) saveServer(_ context.Context, in gitforge.ServerInput) error {
	_, err := gitforge.Default.SaveServer(in)
	return err
}
func (localGitForge) toggleServer(_ context.Context, id string, on bool) error {
	return gitforge.Default.SetServerEnabled(id, on)
}
func (localGitForge) deleteServer(_ context.Context, id string) error {
	return gitforge.Default.DeleteServer(id)
}
func (localGitForge) testServer(ctx context.Context, id string) (string, error) {
	srv, err := gitforge.Default.Get(id)
	if err != nil {
		return "", err
	}
	return srv.Test(ctx)
}

type serverGitForge struct {
	remote *remoteDesktop
	id     string
}

func (s serverGitForge) where() string { return "the server " + s.remote.label() }
func (s serverGitForge) page() string  { return s.id }
func (s serverGitForge) status(ctx context.Context) (gitforge.Status, error) {
	var st gitforge.Status
	err := s.remote.client.json(ctx, "GET", "/api/git/servers", nil, &st)
	return st, err
}
func (s serverGitForge) setEnabled(ctx context.Context, on bool) error {
	return s.remote.client.json(ctx, "POST", "/api/git/servers/enable", map[string]bool{"enabled": on}, nil)
}
func (s serverGitForge) saveServer(ctx context.Context, in gitforge.ServerInput) error {
	return s.remote.client.json(ctx, "POST", "/api/git/servers/save", in, nil)
}
func (s serverGitForge) toggleServer(ctx context.Context, id string, on bool) error {
	return s.remote.client.json(ctx, "POST", "/api/git/servers/toggle", map[string]any{"id": id, "enabled": on}, nil)
}
func (s serverGitForge) deleteServer(ctx context.Context, id string) error {
	return s.remote.client.json(ctx, "POST", "/api/git/servers/delete", map[string]string{"id": id}, nil)
}
func (s serverGitForge) testServer(ctx context.Context, id string) (string, error) {
	var res struct {
		Detail string `json:"detail"`
	}
	err := s.remote.client.json(ctx, "POST", "/api/git/servers/test", map[string]string{"id": id}, &res)
	return res.Detail, err
}

func gitForgeKindLabel(kind string) string {
	switch kind {
	case gitforge.KindGitea:
		return "Gitea / Forgejo"
	case gitforge.KindGitLab:
		return "GitLab"
	case gitforge.KindGitHub:
		return "GitHub / Enterprise"
	case gitforge.KindGit:
		return "Custom / Local Git"
	default:
		return kind
	}
}

func gitForgeKindFromLabel(label string) string {
	switch label {
	case "Gitea / Forgejo":
		return gitforge.KindGitea
	case "GitLab":
		return gitforge.KindGitLab
	case "GitHub / Enterprise":
		return gitforge.KindGitHub
	case "Custom / Local Git":
		return gitforge.KindGit
	default:
		return gitforge.KindGitea
	}
}

func gitForgeAuthLabel(auth string) string {
	switch auth {
	case gitforge.AuthToken:
		return "API token"
	case gitforge.AuthBasic:
		return "Username + password"
	case gitforge.AuthNone:
		return "None (public / local)"
	default:
		return auth
	}
}

func gitForgeAuthFromLabel(label string) string {
	switch label {
	case "API token":
		return gitforge.AuthToken
	case "Username + password":
		return gitforge.AuthBasic
	case "None (public / local)":
		return gitforge.AuthNone
	default:
		return gitforge.AuthToken
	}
}

func (ui *desktopUI) gitServersSettings(source gitForgeSource, header fyne.CanvasObject) fyne.CanvasObject {
	status, err := source.status(context.Background())
	body := container.NewVBox(header)
	if err != nil {
		body.Add(card(settingRow("Could not load Git servers", err.Error(), nil)))
		return body
	}

	reload := func() {
		if ui.prefs.at(source.page()) {
			ui.prefs.showNow(source.page())
		}
	}

	enabledCount := 0
	for _, s := range status.Servers {
		if s.Enabled {
			enabledCount++
		}
	}
	toolSummary := "Hidden from the model while disabled."
	if status.Enabled && enabledCount > 0 {
		toolSummary = fmt.Sprintf("Exposes the unified git_forge tool for %d enabled server(s).", enabledCount)
	} else if status.Enabled {
		toolSummary = "Enabled, but hidden from the model until at least one server is enabled below."
	}

	body.Add(sectionTitle("Agent tool"))
	body.Add(card(settingRow(
		"Enable custom Git servers tool",
		toolSummary,
		newToggle(status.Enabled, func(on bool) {
			if err := source.setEnabled(context.Background(), on); err != nil {
				ui.notice("Git servers", err.Error())
				return
			}
			reload()
		}),
	)))

	addBtn := newRow("Add server", iconPlus, stylePrimary, func() {
		ui.openGitServerEditor(source, nil, reload)
	})
	body.Add(padded(18, 8, 2, 0, container.NewBorder(nil, nil, nil, addBtn, textLine("Configured servers", 14, colText))))

	if len(status.Servers) == 0 {
		body.Add(card(settingRow("No custom Git servers yet", "Add a Gitea, Forgejo, GitLab, GitHub Enterprise, or local Git server on "+source.where()+".", nil)))
		return body
	}

	var rows []fyne.CanvasObject
	for _, srv := range status.Servers {
		srv := srv
		detail := fmt.Sprintf("%s · %s · %s", gitForgeKindLabel(srv.Kind), srv.URL, gitForgeAuthLabel(srv.Auth))
		if srv.Auth != gitforge.AuthNone && srv.HasToken {
			detail += " (saved)"
		}
		testBtn := newRow("Test", nil, styleOutline, func() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				msg, testErr := source.testServer(ctx, srv.ID)
				fyne.Do(func() {
					if testErr != nil {
						ui.notice("Git server test failed", testErr.Error())
					} else {
						ui.notice(srv.Name, msg)
					}
				})
			}()
		})
		editBtn := newRow("Edit", nil, styleOutline, func() {
			copySrv := srv
			ui.openGitServerEditor(source, &copySrv, reload)
		})
		delBtn := newRow("Remove", nil, styleOutline, func() {
			if err := source.deleteServer(context.Background(), srv.ID); err != nil {
				ui.notice("Git servers", err.Error())
				return
			}
			reload()
		})
		toggle := newToggle(srv.Enabled, func(on bool) {
			if err := source.toggleServer(context.Background(), srv.ID, on); err != nil {
				ui.notice("Git servers", err.Error())
				return
			}
			reload()
		})
		rows = append(rows, settingRow(srv.Name, detail, controls(toggle, testBtn, editBtn, delBtn)))
	}
	body.Add(card(rows...))
	return body
}

func (ui *desktopUI) openGitServerEditor(source gitForgeSource, existing *gitforge.PublicServer, onSaved func()) {
	title := "Add Git server"
	if existing != nil {
		title = "Edit " + existing.Name
	}

	nameEntry := widget.NewEntry()
	nameEntry.SetPlaceHolder("e.g. Local Gitea, Work GitLab, Local Git")
	urlEntry := widget.NewEntry()
	urlEntry.SetPlaceHolder("https://gitea.example.com or /srv/git")
	userEntry := widget.NewEntry()
	userEntry.SetPlaceHolder("Optional username (required for basic auth)")
	tokenEntry := widget.NewPasswordEntry()
	tokenEntry.SetPlaceHolder("Personal access token or password")

	kindValue := gitforge.KindGitea
	authValue := gitforge.AuthToken
	enabledValue := true
	insecureValue := false

	if existing != nil {
		nameEntry.SetText(existing.Name)
		urlEntry.SetText(existing.URL)
		userEntry.SetText(existing.Username)
		kindValue = existing.Kind
		authValue = existing.Auth
		enabledValue = existing.Enabled
		insecureValue = existing.InsecureTLS
		if existing.HasToken {
			tokenEntry.SetPlaceHolder("Leave empty to keep the saved token")
		}
	}

	kindPick := newPicker(ui.window, gitForgeKindLabel(kindValue), styleField, func(chosen string) {
		kindValue = gitForgeKindFromLabel(chosen)
	})
	kindPick.Options = []string{"Gitea / Forgejo", "GitLab", "GitHub / Enterprise", "Custom / Local Git"}
	kindPick.SetSelected(gitForgeKindLabel(kindValue))

	authPick := newPicker(ui.window, gitForgeAuthLabel(authValue), styleField, func(chosen string) {
		authValue = gitForgeAuthFromLabel(chosen)
	})
	authPick.Options = []string{"API token", "Username + password", "None (public / local)"}
	authPick.SetSelected(gitForgeAuthLabel(authValue))

	errNote := note("")
	errNote.Hide()

	form := container.NewVBox(
		ui.prefs.pageTitle(title, "Git servers", nil),
		card(
			settingStack("Name", "Used by the model to pick this server in git_forge.", nameEntry),
			settingRow("Server type", "Select the forge API or plain/local Git.", sized(220, kindPick.row)),
			settingStack("URL or local folder path", "Base URL of Gitea/GitLab/GitHub Enterprise, or a local Git folder.", urlEntry),
			settingRow("Authentication", "Choose API token, username + password, or none.", sized(220, authPick.row)),
			settingStack("Username", "Optional for token auth; used for basic auth.", userEntry),
			settingStack("API token / password", "Stored privately with 0600 permissions; never shown to models.", tokenEntry),
			settingRow("Skip TLS verification", "Allow self-signed HTTPS certificates for API calls and git operations on local/private servers.", newToggle(insecureValue, func(on bool) { insecureValue = on })),
			settingRow("Enabled", "Include this server in git_forge.", newToggle(enabledValue, func(on bool) { enabledValue = on })),
		),
		errNote,
	)

	cancelBtn := newRow("Cancel", nil, styleOutline, func() { ui.prefs.back() })
	saveBtn := newRow("Save", nil, stylePrimary, func() {
		in := gitforge.ServerInput{
			Name:        strings.TrimSpace(nameEntry.Text),
			Kind:        kindValue,
			URL:         strings.TrimSpace(urlEntry.Text),
			Auth:        authValue,
			Username:    strings.TrimSpace(userEntry.Text),
			Token:       strings.TrimSpace(tokenEntry.Text),
			KeepToken:   existing != nil,
			Enabled:     enabledValue,
			InsecureTLS: insecureValue,
		}
		if existing != nil {
			in.ID = existing.ID
		}
		if err := source.saveServer(context.Background(), in); err != nil {
			errNote.SetText(err.Error())
			errNote.Show()
			return
		}
		ui.prefs.back()
		if onSaved != nil {
			onSaved()
		}
	})

	ui.prefs.push(settingsFrame{
		content: form,
		actions: []fyne.CanvasObject{cancelBtn, saveBtn},
	})
}
