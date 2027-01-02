// SPDX-License-Identifier: MPL-2.0

package server

import (
	"net/http"

	"1loop/internal/core"
)

// localBusy tells the phone whether its engine still works for the user: a
// turn, a message waiting for one, a background command, an open terminal or
// a transfer. In the background, the app stops an engine that stays idle.
func (server *headlessServer) localBusy(w http.ResponseWriter, r *http.Request) {
	server.loopyMu.Lock()
	woken := server.loopy
	server.loopyMu.Unlock()
	busy := woken != nil && (woken.Busy() || woken.Wakes()) // its routines go on without the app
	busy = busy || server.leader.Busy() || server.transfers.Active()
	server.mu.Lock()
	defer server.mu.Unlock()
	for _, chat := range server.panelContextsLocked() {
		if chat.run != nil || len(chat.queue) > 0 || len(chat.steer) > 0 {
			busy = true
		}
		for _, task := range chat.tasks.Snapshot() {
			busy = busy || task.Running
		}
		for _, tab := range chat.tabs {
			if tab.terminal != nil {
				select {
				case <-tab.terminal.done:
				default:
					busy = true // its programs end with the engine
				}
			}
		}
	}
	core.WriteJSON(w, 200, map[string]bool{"busy": busy})
}
