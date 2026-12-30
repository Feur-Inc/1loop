// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
	"1loop/internal/sshmachine"
)

// machineWindow is a window with the same folder as a project of this
// computer and of an SSH machine, a chat in each, and a paired phone's calls.
func machineWindow(t *testing.T) (ui *desktopUI, folder string, call func(method, path string, body any) (int, map[string]any)) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	test.NewTempApp(t)
	ui, _ = twoWindows(t)
	ui.windows = ui.windows[:1]
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		if ui.saveTimer != nil {
			ui.saveTimer.Stop()
		}
		ui.persist(true) // no save is still writing when its folder goes
	})
	ui.ctx = ctx
	ui.window = test.NewWindow(nil)
	ui.window.SetContent(ui.build())
	ui.window.Resize(fyne.NewSize(1200, 800))
	folder = filepath.Join(t.TempDir(), "site")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	folder, _ = filepath.EvalSymlinks(folder)
	ui.projects = []string{folder}
	ui.cfg.Workspace = folder
	ui.sshMachines = []sshmachine.Settings{{ID: "m1", Name: "build-box", Host: "127.0.0.1", Port: 1, User: "u", Auth: "password", Projects: "/srv"}} // nothing listens there
	ui.machineProjects = map[string][]string{"m1": {folder}}
	ui.chats = []*conversation{
		{ID: "here", Title: "Fix the parser", Config: agent.Config{Workspace: folder}},
		{ID: "there", Title: "Deploy the site", Config: agent.Config{Workspace: folder, MachineID: "m1"}},
		{ID: "gone", Title: "On a removed machine", Config: agent.Config{Workspace: folder, MachineID: "m9"}},
	}
	ui.setDevices([]remoteapi.PairedDevice{{Name: "Pixel", TokenHash: remoteapi.TokenHash("pixel")}})
	routes := remoteapi.NewMux(ui.ensureRemote(), false)
	call = func(method, path string, body any) (int, map[string]any) {
		data, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, strings.NewReader(string(data)))
		req.Header.Set("Authorization", "Bearer pixel")
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, req)
		out := map[string]any{}
		json.Unmarshal(recorder.Body.Bytes(), &out)
		return recorder.Code, out
	}
	return ui, folder, call
}

// The phone lists the projects and chats of the desktop's SSH machines
// beside its own, as the sidebar does, and says which machine they are on.
func TestPhoneListsSSHMachines(t *testing.T) {
	ui, folder, call := machineWindow(t)
	there := "ssh:m1|" + folder
	ui.pinned = []string{projectKey(sshTarget("m1"), folder), projectKey(serverTarget("https://box:1"), "/srv")}
	ui.openLocalChat(ui.chatByID("there"))

	code, state := call("GET", "/api/state", nil)
	if code != 200 {
		t.Fatalf("state: %d %v", code, state)
	}
	workspaces, machines := map[string]any{}, map[string]any{}
	for _, chat := range state["chats"].([]any) {
		chat := chat.(map[string]any)
		workspaces[chat["id"].(string)], machines[chat["id"].(string)] = chat["workspace"], chat["machine"]
	}
	if len(workspaces) != 2 || workspaces["here"] != folder || workspaces["there"] != there {
		t.Errorf("chats' folders: %v", workspaces)
	}
	if machines["here"] != nil || machines["there"] != "build-box" {
		t.Errorf("chats' machines: %v", machines)
	}
	if projects := state["projects"].([]any); len(projects) != 2 || projects[0] != folder || projects[1] != there {
		t.Errorf("projects: %v", projects)
	}
	if on := state["projectMachines"].(map[string]any); len(on) != 1 || on[there] != "m1" {
		t.Errorf("projects' machines: %v", on)
	}
	if listed := state["machines"].([]any); len(listed) != 1 || listed[0].(map[string]any)["label"] != "build-box" {
		t.Errorf("machines: %v", listed)
	}
	if state["current"] != "there" || state["workspace"] != there {
		t.Errorf("open: chat %v in %v", state["current"], state["workspace"])
	}
	if pinned := state["sidebar"].(map[string]any)["pinned"].([]any); len(pinned) != 1 || pinned[0] != "project:"+there {
		t.Errorf("pinned: %v", pinned)
	}
	if _, found := call("GET", "/api/search?q=deploy", nil); !strings.Contains(toJSON(found), `"there"`) {
		t.Errorf("search: %v", found)
	}
}

func toJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// What the phone sends goes to the computer its project or chat is on, even
// when both have a folder of that path.
func TestPhoneSendsToTheRightMachine(t *testing.T) {
	ui, folder, call := machineWindow(t)
	there := "ssh:m1|" + folder
	ui.chatByID("there").run, ui.chatByID("here").run = &chatRun{cancel: func() {}}, &chatRun{cancel: func() {}}
	for _, step := range []struct{ chat, machine string }{{"there", "m1"}, {"here", ""}, {"there", "m1"}} {
		if code, reply := call("POST", "/api/send", map[string]any{"chat": step.chat, "text": "go on", "mode": "queue"}); code != 200 {
			t.Fatalf("send to %s: %d %v", step.chat, code, reply)
		}
		if ui.current != ui.chatByID(step.chat) || ui.cfg.MachineID != step.machine {
			t.Fatalf("sent to %s: the window works on machine %q", step.chat, ui.cfg.MachineID)
		}
	}
	if here, there := len(ui.chatByID("here").queue), len(ui.chatByID("there").queue); here != 1 || there != 2 {
		t.Errorf("queued: %d here, %d there", here, there)
	}

	// New chats. No model is set up: the window is on the project, and says so.
	for _, step := range []struct{ workspace, machine string }{{there, "m1"}, {folder, ""}, {there, "m1"}} {
		if code, _ := call("POST", "/api/send", map[string]any{"workspace": step.workspace, "text": "start"}); code != 409 {
			t.Fatalf("a chat without a model: %d", code)
		}
		if ui.current != nil || ui.cfg.MachineID != step.machine || ui.cfg.Workspace != folder {
			t.Fatalf("new chat in %s: machine %q, folder %s", step.workspace, ui.cfg.MachineID, ui.cfg.Workspace)
		}
	}
	for _, unknown := range []string{"ssh:m1|/etc", "ssh:m9|" + folder} {
		if code, reply := call("POST", "/api/send", map[string]any{"workspace": unknown, "text": "start"}); code != 409 || reply["error"] != errNoProject.Error() {
			t.Errorf("a new chat in %s: %d %v", unknown, code, reply)
		}
	}
	if len(ui.chats) != 3 {
		t.Errorf("%d chats", len(ui.chats))
	}
}

// A chat on screen in another window gets the phone's message there, not in
// the chat the first window shows.
func TestPhoneSendsToAChatInAnotherWindow(t *testing.T) {
	ui, _, call := machineWindow(t)
	other := &desktopUI{desktopApp: ui.desktopApp}
	other.window = test.NewWindow(nil)
	other.window.SetContent(other.build())
	ui.windows = append(ui.windows, other)
	there, here := ui.chatByID("there"), ui.chatByID("here")
	there.run, here.run = &chatRun{cancel: func() {}}, &chatRun{cancel: func() {}}
	ui.openLocalChat(here)
	other.openLocalChat(there)
	if code, reply := call("POST", "/api/send", map[string]any{"chat": "there", "text": "go on"}); code != 200 {
		t.Fatalf("send: %d %v", code, reply)
	}
	if len(there.queue) != 1 || len(here.queue) != 0 || ui.current != here {
		t.Errorf("queued: %d there, %d here", len(there.queue), len(here.queue))
	}
}

// Variables, repositories, files and the start screen's panel follow the
// project's machine too.
func TestPhoneProjectRoutesOnAMachine(t *testing.T) {
	ui, folder, call := machineWindow(t)
	there := "ssh:m1|" + folder
	if code, reply := call("POST", "/api/projects/env", remoteapi.ProjectEnv{Path: there, Env: map[string]string{"STAGE": "prod"}}); code != 200 {
		t.Fatalf("save the variables: %d %v", code, reply)
	}
	if env := ui.projectEnvOf(sshTarget("m1"), folder); env["STAGE"] != "prod" || len(ui.projectEnvOf(localTarget, folder)) != 0 {
		t.Errorf("variables on the machine %v, here %v", env, ui.projectEnvOf(localTarget, folder))
	}
	if code, _ := call("GET", "/api/projects/model?path="+url.QueryEscape(there), nil); code != 200 {
		t.Errorf("the default model: %d", code)
	}
	for _, path := range []string{"/api/files?workspace=", "/api/projects/memory?workspace=", "/api/git?project="} {
		if code, reply := call("GET", path+url.QueryEscape(there), nil); code == 200 || !strings.Contains(toJSON(reply), "build-box") {
			t.Errorf("%s: %d %v", path, code, reply)
		}
	}
	if code, _ := call("GET", "/api/chats/"+url.PathEscape("home:"+there)+"/panel", nil); code != 200 {
		t.Fatalf("the start screen's panel: %d", code)
	}
	if ui.remote.takePanelHome(folder) != nil {
		t.Error("a chat of this computer takes the machine's panel")
	}
	if home := ui.remote.takePanelHome(there); home == nil || home.Config.MachineID != "m1" || home.Config.Workspace != folder {
		t.Errorf("the machine's panel: %+v", home)
	}
}

// Deleting a project of this computer from the phone leaves the chats of an
// SSH machine's folder of the same path, and the machine's own is refused.
func TestPhoneDeletesOnlyThisComputersProject(t *testing.T) {
	ui, folder, call := machineWindow(t)
	there := "ssh:m1|" + folder
	ui.openLocalChat(ui.chatByID("there"))
	if code, reply := call("POST", "/api/projects/delete", map[string]any{"path": there, "confirm": there}); code != 400 || !strings.Contains(toJSON(reply), "build-box") {
		t.Fatalf("delete on the machine: %d %v", code, reply)
	}
	code, reply := call("POST", "/api/projects/delete", map[string]any{"path": folder, "confirm": folder})
	if code != 200 {
		t.Fatalf("delete: %d %v", code, reply)
	}
	if projects := reply["projects"].([]any); len(projects) != 1 || projects[0] != there {
		t.Errorf("the phone's projects after it: %v", projects)
	}
	if ids := chatIDs(ui.chats); !slices.Equal(ids, []string{"there", "gone"}) {
		t.Errorf("chats left: %v", ids)
	}
	if ui.cfg.MachineID != "m1" || ui.cfg.Workspace != folder {
		t.Errorf("the window left the machine's project: %q %s", ui.cfg.MachineID, ui.cfg.Workspace)
	}
}
