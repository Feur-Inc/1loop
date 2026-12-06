// SPDX-License-Identifier: MPL-2.0

package gitforge

import (
	"net/http"

	"1loop/internal/core"
)

// Handlers are installed behind the execution target's existing pairing
// authorization, matching githubconnector.Handlers.
func Handlers() map[string]http.HandlerFunc {
	answer := func(w http.ResponseWriter, err error) {
		if err != nil {
			core.Fail(w, http.StatusBadRequest, err.Error())
			return
		}
		core.WriteJSON(w, http.StatusOK, Default.Status())
	}
	return map[string]http.HandlerFunc{
		"GET /api/git/servers": func(w http.ResponseWriter, r *http.Request) {
			answer(w, nil)
		},
		"POST /api/git/servers/enable": func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Enabled bool `json:"enabled"`
			}
			if core.ReadJSON(r, &body) != nil {
				core.Fail(w, http.StatusBadRequest, "Invalid Git servers state")
				return
			}
			answer(w, Default.SetEnabled(body.Enabled))
		},
		"POST /api/git/servers/save": func(w http.ResponseWriter, r *http.Request) {
			var body ServerInput
			if core.ReadJSON(r, &body) != nil {
				core.Fail(w, http.StatusBadRequest, "Invalid Git server configuration")
				return
			}
			_, err := Default.SaveServer(body)
			answer(w, err)
		},
		"POST /api/git/servers/toggle": func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				ID      string `json:"id"`
				Enabled bool   `json:"enabled"`
			}
			if core.ReadJSON(r, &body) != nil {
				core.Fail(w, http.StatusBadRequest, "Invalid Git server toggle")
				return
			}
			answer(w, Default.SetServerEnabled(body.ID, body.Enabled))
		},
		"POST /api/git/servers/delete": func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				ID string `json:"id"`
			}
			if core.ReadJSON(r, &body) != nil {
				core.Fail(w, http.StatusBadRequest, "Invalid Git server delete request")
				return
			}
			answer(w, Default.DeleteServer(body.ID))
		},
		"POST /api/git/servers/test": func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				ID string `json:"id"`
			}
			if core.ReadJSON(r, &body) != nil {
				core.Fail(w, http.StatusBadRequest, "Invalid Git server test request")
				return
			}
			srv, err := Default.Get(body.ID)
			if err != nil {
				core.Fail(w, http.StatusBadRequest, err.Error())
				return
			}
			detail, err := srv.Test(r.Context())
			if err != nil {
				core.Fail(w, http.StatusBadRequest, err.Error())
				return
			}
			core.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
		},
	}
}
