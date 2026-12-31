// SPDX-License-Identifier: MPL-2.0

package server

// The server's test environments (internal/testenv): its projects' agents
// take turns on them, its clients add them and choose each project's.

import (
	"net/http"
	"slices"

	"1loop/internal/agent"
	"1loop/internal/remoteapi"
	"1loop/internal/testenv"
)

// startEnvironments makes the line move, once the models are there for the
// agents it starts.
func (server *headlessServer) startEnvironments() {
	server.environments.Start(testenv.Host{
		Chats: func(ids []string) map[string]testenv.ChatState {
			server.mu.Lock()
			defer server.mu.Unlock()
			if server.closing || server.ctx.Err() != nil {
				return nil
			}
			out := map[string]testenv.ChatState{}
			for _, id := range ids {
				if chat := server.chatLocked(id); chat != nil {
					busy := chat.run != nil || slices.ContainsFunc(chat.tasks.Snapshot(), func(task agent.BackgroundTaskInfo) bool { return task.Running })
					out[id] = testenv.ChatState{Title: chat.Title, Project: server.environmentProjectLocked(chat.Config.Workspace), Busy: busy}
				}
			}
			return out
		},
		Tell: func(id string, message testenv.Message) {
			server.mu.Lock()
			defer server.mu.Unlock()
			chat := server.chatLocked(id)
			if chat == nil || server.closing {
				return
			}
			told := agent.EnvironmentWake(message.Text)
			if message.Wake || chat.run != nil {
				server.wakeLocked(chat, told)
				return
			}
			server.addLocked(chat, agent.ChatItem{Kind: "note", Text: agent.WakeSummary(told)})
			server.changedLocked(chat, len(chat.Items)-1)
		},
		Changed: func(chats []string) {
			server.mu.Lock()
			defer server.mu.Unlock()
			for _, id := range chats {
				if chat := server.chatLocked(id); chat != nil {
					server.broadcastLocked("meta", server.metaLocked(chat))
				}
			}
		},
	})
}

// environmentProjectLocked is the key a folder's access is kept under: its
// project's folder, a worktree's being its project's.
func (server *headlessServer) environmentProjectLocked(folder string) string {
	if project := server.worktrees[folder]; project != "" {
		return project
	}
	return folder
}

func (server *headlessServer) environmentHandlers() map[string]http.HandlerFunc {
	return server.environments.Handlers(func(path string) (string, bool) {
		server.mu.Lock()
		defer server.mu.Unlock()
		return path, slices.Contains(server.projects, path)
	})
}

// moveEnvironmentAccess follows projects renamed (destination) or deleted
// ("") under path.
func moveEnvironmentAccess(environments *testenv.Manager, path, destination string) {
	environments.MoveProjects(func(project string) string {
		switch {
		case !remoteapi.ProjectWithin(path, project):
			return project
		case destination == "":
			return ""
		}
		return remoteapi.MovedProject(path, destination, project)
	})
}
