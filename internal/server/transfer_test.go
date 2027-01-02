// SPDX-License-Identifier: MPL-2.0

package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"1loop/internal/agent"
	"1loop/internal/projectsync"
)

// moveModel writes a.txt, then b.txt, then answers, whoever asks.
func moveModel(t *testing.T) (string, chan string) {
	t.Helper()
	prompts := make(chan string, 64)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var request struct {
			Messages []struct{ Role, Content string }
		}
		json.Unmarshal(body, &request)
		results := 0
		for _, message := range request.Messages {
			if message.Role == "tool" {
				results++
			}
		}
		prompts <- string(body)
		w.Header().Set("Content-Type", "text/event-stream")
		call := func(name, text string) {
			args, _ := json.Marshal(map[string]string{"path": name, "old_text": "", "new_text": text})
			quoted, _ := json.Marshal(string(args))
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c%d\",\"type\":\"function\",\"function\":{\"name\":\"edit_file\",\"arguments\":%s}}]}}]}\n\n", results, quoted)
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		}
		switch results {
		case 0:
			time.Sleep(300 * time.Millisecond) // the pause is asked during this step
			call("a.txt", "from the first device\n")
		case 1:
			call("b.txt", "from the second device\n")
		default:
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Both files are written.\"}}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(model.Close)
	return model.URL + "/v1", prompts
}

func movingServer(t *testing.T, name, url string) (*headlessServer, string) {
	t.Helper()
	server, root, _ := testServer(t)
	server.name, server.fingerprint = name, name
	server.cfg = agent.Config{Provider: "compatible", ConnectionID: name, Model: "m", BaseURL: url, Workspace: root}
	server.approvalMode = "yolo"
	return server, root
}

// A task at work goes on on the other device (#18): the first step here, the
// second there, with what waited in the queue.
func TestTransferRunningChat(t *testing.T) {
	url, _ := moveModel(t)
	first, root := movingServer(t, "first", url)
	second, secondRoot := movingServer(t, "second", url)
	project := filepath.Join(root, "site")
	os.MkdirAll(project, 0755)
	first.mu.Lock()
	first.projects = append(first.projects, project)
	cfg := first.cfg
	cfg.Workspace = project
	chat := &serverChat{ID: "chat1", Title: "Two files", Config: cfg, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}}
	first.chats = append(first.chats, chat)
	first.runLocked(chat, agent.Message{Role: "user", Content: "write both files"})
	chat.queue = append(chat.queue, agent.Message{Role: "user", Content: "and then this"})
	first.mu.Unlock()

	transfer := peerTransfer(t, first, second, projectsync.Working(first.workingChats())[0], true)
	if err := transfer.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	second.mu.Lock()
	moved := second.chatLocked("chat1")
	second.mu.Unlock()
	if moved == nil {
		t.Fatal("the chat did not arrive")
	}
	waitIdle(t, second, moved)
	there := filepath.Join(secondRoot, "site")
	for name, want := range map[string]string{"a.txt": "from the first device\n", "b.txt": "from the second device\n"} {
		if data, _ := os.ReadFile(filepath.Join(there, name)); string(data) != want {
			t.Errorf("%s there: %q", name, data)
		}
	}
	if _, err := os.Stat(filepath.Join(project, "b.txt")); err == nil {
		t.Error("the second step ran on the first device")
	}
	second.mu.Lock()
	text := ""
	for _, message := range moved.History {
		text += message.Role + ": " + message.Content + "\n"
	}
	if moved.Config.Workspace != there || moved.Config.Model != "m" || !slices.Contains(second.projects, there) {
		t.Errorf("there: %+v %v", moved.Config, second.projects)
	}
	second.mu.Unlock()
	for _, want := range []string{"[Task transferred here from first]", "Both files are written.", "and then this"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing there", want)
		}
	}
	first.mu.Lock()
	if chat.run != nil || len(chat.queue) > 0 || chat.Away != nil || chat.Twin == nil || first.summariesLocked()[0].Twin.Device != "second" {
		t.Errorf("here: running %v, %d queued, %+v, %+v", chat.run != nil, len(chat.queue), chat.Away, chat.Twin)
	}
	for _, item := range chat.Items {
		if item.Kind == "error" {
			t.Errorf("an error here: %s", item.Text)
		}
	}
	first.mu.Unlock()

	// The copy that stays is used as any chat. One on its way takes nothing,
	// whatever is typed, until it is over.
	send := func(text string) *httptest.ResponseRecorder {
		reply := httptest.NewRecorder()
		first.send(reply, httptest.NewRequest("POST", "/api/send", strings.NewReader(`{"chat":"chat1","text":"`+text+`"}`)))
		return reply
	}
	if reply := send("hello"); reply.Code != 200 {
		t.Fatalf("the copy refuses a message: %d %s", reply.Code, reply.Body)
	}
	waitIdle(t, first, chat)
	first.mu.Lock()
	chat.Away = chat.Twin.Copy()
	first.mu.Unlock()
	for _, text := range []string{"hello", "/goal tidy up", "/subchat tidy up"} {
		if reply := send(text); reply.Code < 400 || !strings.Contains(reply.Body.String(), "is on second now") {
			t.Fatalf("%s: %d %s", text, reply.Code, reply.Body)
		}
	}
	request := httptest.NewRequest("POST", "/api/chats/chat1/continue", nil)
	request.SetPathValue("id", "chat1")
	for _, state := range []string{projectsync.Leaving, projectsync.Arriving} { // it would work on both
		chat.Away.State = state
		reply := httptest.NewRecorder()
		if first.continueHere(reply, request); reply.Code != 409 || chat.Away == nil {
			t.Fatalf("continued while %s: %d", state, reply.Code)
		}
	}
	chat.Away.State = projectsync.Gone
	reply := httptest.NewRecorder()
	first.continueHere(reply, request)
	if reply.Code != 200 || chat.Away != nil {
		t.Fatalf("continue: %d %s", reply.Code, reply.Body)
	}
}

// peerTransfer sends work from a server to another one, over HTTPS.
func peerTransfer(t *testing.T, first, second *headlessServer, work projectsync.Work, keep bool) *projectsync.Transfer {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(projectsync.TransferRoute, second.syncEngine().ServeTransfer)
	listener := httptest.NewTLSServer(mux)
	t.Cleanup(listener.Close)
	sum := sha256.Sum256(listener.Certificate().Raw)
	return &projectsync.Transfer{Local: first.syncEngine(), Peer: projectsync.Peer{URL: listener.URL, Token: "t", Fingerprint: hex.EncodeToString(sum[:])},
		Name: first.name, PeerName: second.name, Push: true, Project: work.Project, Chats: work.Chats, Keep: keep, Title: work.Title}
}

// A device that cannot take the task leaves it at work here.
func TestTransferGoesBack(t *testing.T) {
	url, _ := moveModel(t)
	first, root := movingServer(t, "first", url)
	second, _ := movingServer(t, "second", url)
	second.cfg.Model = "" // nothing to go on with there
	first.mu.Lock()
	chat := &serverChat{ID: "chat1", Title: "Two files", Config: first.cfg, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}}
	first.chats = append(first.chats, chat)
	first.runLocked(chat, agent.Message{Role: "user", Content: "write both files"})
	first.mu.Unlock()
	err := peerTransfer(t, first, second, projectsync.Work{Project: root, Chats: []string{"chat1"}}, true).Run(t.Context())
	if err == nil || !strings.Contains(err.Error(), "Configure a provider") {
		t.Fatalf("transferred: %v", err)
	}
	waitIdle(t, first, chat)
	if data, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(data) != "from the second device\n" {
		t.Errorf("the task did not go on here: b.txt %q", data)
	}
	if chat.Away != nil {
		t.Error("still away")
	}
}

// Stopped in the middle, both servers start again from their disk: the task
// goes on where it was.
func TestTransferAfterARestart(t *testing.T) {
	url, _ := moveModel(t)
	first, root := movingServer(t, "first", url)
	first.mu.Lock()
	chat := &serverChat{ID: "chat1", Title: "Two files", Config: first.cfg, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}}
	first.chats = append(first.chats, chat)
	first.runLocked(chat, agent.Message{Role: "user", Content: "write both files"})
	first.mu.Unlock()
	engine := first.syncEngine()
	opening := projectsync.Opening{ID: "transfer-1", Leaves: true, Project: root, Device: "second", Chats: []string{"chat1"}, Keep: true, Between: "a+b"}
	if _, err := engine.Open(t.Context(), opening); err != nil {
		t.Fatal(err)
	}
	for {
		busy, err := engine.Hold(t.Context(), opening.ID, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(busy) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	first.mu.Lock()
	if err := first.saveSettingsLocked(); err != nil {
		t.Fatal(err)
	}
	if err := first.saveLocked(); err != nil {
		t.Fatal(err)
	}
	first.mu.Unlock()

	again, err := newHeadlessServer(t.Context(), first.root, first.dir, "")
	if err != nil {
		t.Fatal(err)
	}
	again.name, again.fingerprint = "first", "first"
	chat = again.chatLocked("chat1")
	if chat.Away == nil || chat.Away.State != projectsync.Leaving {
		t.Fatalf("forgotten: %+v", chat.Away)
	}
	again.resumeTransfers()
	waitIdle(t, again, chat)
	if data, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(data) != "from the second device\n" || chat.Away != nil {
		t.Fatalf("it does not go on: %q %+v", data, chat.Away)
	}
}

// A whole project with a parent and its subchat, for good: the source has
// nothing left of it.
func TestTransferProjectForGood(t *testing.T) {
	url, _ := moveModel(t)
	first, root := movingServer(t, "first", url)
	second, secondRoot := movingServer(t, "second", url)
	project := filepath.Join(root, "site")
	os.MkdirAll(project, 0755)
	os.WriteFile(filepath.Join(project, ".env"), []byte("A=1"), 0600)
	first.mu.Lock()
	first.projects = append(first.projects, project)
	first.setProjectEnvLocked(project, map[string]string{"TOKEN": "x"})
	cfg := first.cfg
	cfg.Workspace = project
	parent := &serverChat{ID: "parent", Title: "Parent", Config: cfg, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}, Goal: &agent.GoalState{}}
	child := &serverChat{ID: "child", Title: "Child", Config: cfg, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}, Subchat: &agent.SubchatLink{Parent: "parent"}, ReportTo: []string{"parent"}}
	first.chats = append(first.chats, parent, child)
	first.runLocked(child, agent.Message{Role: "user", Content: "write both files"})
	first.mu.Unlock()
	if err := peerTransfer(t, first, second, projectsync.Work{Project: project}, false).Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(project); !os.IsNotExist(err) {
		t.Error("the folder is still there")
	}
	first.mu.Lock()
	if slices.Contains(first.projects, project) || len(first.chats) != 0 || first.projectEnv[project] != nil {
		t.Errorf("left here: %v, %d chats", first.projects, len(first.chats))
	}
	first.mu.Unlock()
	second.mu.Lock()
	there := second.chatLocked("child")
	second.mu.Unlock()
	waitIdle(t, second, there)
	second.mu.Lock()
	defer second.mu.Unlock()
	folder := filepath.Join(secondRoot, "site")
	if data, _ := os.ReadFile(filepath.Join(folder, ".env")); string(data) != "A=1" || second.projectEnv[folder]["TOKEN"] != "x" {
		t.Error("the secrets did not follow")
	}
	if there.Subchat == nil || there.Subchat.Parent != "parent" {
		t.Errorf("no longer a subchat: %+v", there.Subchat)
	}
	reported := false
	for _, message := range second.chatLocked("parent").History {
		reported = reported || strings.Contains(message.Content, "Both files are written.")
	}
	if !reported {
		t.Error("its parent was not told")
	}
}

// A chat without a folder goes with its own.
func TestTransferScratchChat(t *testing.T) {
	url, _ := moveModel(t)
	first, _ := movingServer(t, "first", url)
	second, _ := movingServer(t, "second", url)
	folder, err := agent.NewScratchWorkspace(first.scratchBase())
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(folder, "note.txt"), []byte("n"), 0644)
	cfg := first.cfg
	cfg.Workspace, cfg.Scratch = folder, folder
	first.chats = append(first.chats, &serverChat{ID: "chat1", Title: "Loose", Config: cfg, Todo: &agent.TodoState{}, Cache: &agent.ContextCache{}, queue: []agent.Message{{Role: "user", Content: "write both files"}}})
	work := projectsync.Working(first.workingChats())
	if len(work) != 1 || work[0].Chats != nil {
		t.Fatalf("%+v", work)
	}
	if err := peerTransfer(t, first, second, work[0], false).Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	second.mu.Lock()
	chat := second.chatLocked("chat1")
	second.mu.Unlock()
	waitIdle(t, second, chat)
	if data, _ := os.ReadFile(filepath.Join(chat.Config.Workspace, "note.txt")); string(data) != "n" || !chat.Config.InScratch() || filepath.Dir(chat.Config.Workspace) != second.scratchBase() {
		t.Errorf("%q in %+v", data, chat.Config)
	}
	if slices.Contains(second.projects, chat.Config.Workspace) {
		t.Error("its folder became a project")
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) || len(first.chats) != 0 {
		t.Error("it is still on the first device")
	}
}
