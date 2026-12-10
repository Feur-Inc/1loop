// SPDX-License-Identifier: MPL-2.0

package ipc

import "encoding/json"

// Status is GET /api/ipc/status: a snapshot of the running desktop app.
type Status struct {
	Version          string            `json:"version"`
	PID              int               `json:"pid"`
	ApprovalMode     string            `json:"approval_mode"`
	InLoopy          bool              `json:"in_loopy"`
	ActiveChat       *ChatRef          `json:"active_chat,omitempty"`
	ActiveWorkspace  string            `json:"active_workspace,omitempty"`
	ProjectsCount    int               `json:"projects_count"`
	ChatsCount       int               `json:"chats_count"`
	RunningChats     []ChatRef         `json:"running_chats"`
	PendingApprovals []PendingApproval `json:"pending_approvals"`
	PendingQuestions []PendingQuestion `json:"pending_questions"`
	Windows          []WindowInfo      `json:"windows"`
}

// ChatRef identifies a chat and its live run state.
type ChatRef struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Workspace string `json:"workspace"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Running   bool   `json:"running"`
	Paused    bool   `json:"paused,omitempty"`
	Failed    bool   `json:"failed,omitempty"`
	Queued    int    `json:"queued,omitempty"`
}

// WindowInfo summarizes one open 1loop desktop window.
type WindowInfo struct {
	Index     int    `json:"index"`
	Main      bool   `json:"main"`
	Focused   bool   `json:"focused"`
	InLoopy   bool   `json:"in_loopy"`
	Workspace string `json:"workspace,omitempty"`
	ChatID    string `json:"chat_id,omitempty"`
	ChatTitle string `json:"chat_title,omitempty"`
}

// PendingApproval is a tool or edit approval currently waiting on the user.
type PendingApproval struct {
	ID        string `json:"id"`
	Chat      string `json:"chat"`
	ChatTitle string `json:"chat_title,omitempty"`
	Title     string `json:"title"`
	Preview   string `json:"preview,omitempty"`
	Review    bool   `json:"review,omitempty"`
}

// PendingQuestion is a request_user_input prompt currently waiting on the user.
type PendingQuestion struct {
	ID        string `json:"id"`
	Chat      string `json:"chat"`
	ChatTitle string `json:"chat_title,omitempty"`
	Count     int    `json:"count"`
}

// OpenRequest is POST /api/ipc/open.
type OpenRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Chat      string `json:"chat,omitempty"`
	NewChat   bool   `json:"new_chat,omitempty"`
	Loopy     bool   `json:"loopy,omitempty"`
	Focus     *bool  `json:"focus,omitempty"` // nil defaults to true
}

// OpenReply is the response to POST /api/ipc/open.
type OpenReply struct {
	OK        bool   `json:"ok"`
	Workspace string `json:"workspace,omitempty"`
	Chat      string `json:"chat,omitempty"`
	InLoopy   bool   `json:"in_loopy,omitempty"`
}

// ShowRequest is POST /api/ipc/window/show.
type ShowRequest struct {
	Chat string `json:"chat,omitempty"`
}

// Event is one server-sent event from GET /api/ipc/events or GET /api/events.
type Event struct {
	Event string          `json:"event"`
	ID    string          `json:"id,omitempty"`
	Data  json.RawMessage `json:"data"`
}

// TurnEndEvent is the payload of the "turn_end" event.
type TurnEndEvent struct {
	Chat        string `json:"chat"`
	Title       string `json:"title,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
	Ended       string `json:"ended"` // "done", "stopped", or "failed"
	Paused      bool   `json:"paused,omitempty"`
	LastMessage string `json:"last_message,omitempty"`
}

// TurnStartEvent is the payload of the "turn_start" event.
type TurnStartEvent struct {
	Chat      string `json:"chat"`
	Title     string `json:"title,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
}
