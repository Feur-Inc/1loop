// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"net/http"

	"1loop/internal/core"
)

// Input is an environment as a settings page saves or tests it. The page
// never receives the secrets: keep says to leave them as they are.
type Input struct {
	Environment Environment `json:"environment"`
	Secrets     Secrets     `json:"secrets"`
	Keep        bool        `json:"keep"`
}

// ProjectAccess is what a project's agents may use.
type ProjectAccess struct {
	Environments []string `json:"environments"`
}

// Handlers are the manager's routes, behind the 1loop's own authorization.
// project is the access key of a folder a client names, false when it is
// not a project here.
func (manager *Manager) Handlers(project func(path string) (string, bool)) map[string]http.HandlerFunc {
	answer := func(w http.ResponseWriter, err error) {
		if err != nil {
			core.Fail(w, http.StatusBadRequest, err.Error())
			return
		}
		core.WriteJSON(w, http.StatusOK, manager.Overview())
	}
	// body reads the request, or answers that it is wrong.
	body := func(w http.ResponseWriter, r *http.Request, into any) bool {
		if core.ReadJSON(r, into) != nil {
			core.Fail(w, http.StatusBadRequest, "Invalid test environment request")
			return false
		}
		return true
	}
	access := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		key, ok := project(r.URL.Query().Get("path"))
		if !ok {
			core.Fail(w, http.StatusNotFound, "This project does not exist")
		}
		return key, ok
	}
	return map[string]http.HandlerFunc{
		"GET /api/environments": func(w http.ResponseWriter, r *http.Request) { answer(w, nil) },
		"GET /api/environments/devices": func(w http.ResponseWriter, r *http.Request) {
			devices, err := Devices(r.Context())
			if err != nil {
				answer(w, err)
				return
			}
			core.WriteJSON(w, http.StatusOK, map[string]any{"devices": devices})
		},
		"POST /api/environments/save": func(w http.ResponseWriter, r *http.Request) {
			var input Input
			if body(w, r, &input) {
				_, err := manager.Save(input.Environment, input.Secrets, input.Keep)
				answer(w, err)
			}
		},
		"POST /api/environments/test": func(w http.ResponseWriter, r *http.Request) {
			var input Input
			if !body(w, r, &input) {
				return
			}
			result, err := manager.Test(r.Context(), input.Environment, input.Secrets, input.Keep)
			if err != nil {
				answer(w, err)
				return
			}
			core.WriteJSON(w, http.StatusOK, result)
		},
		"POST /api/environments/delete": func(w http.ResponseWriter, r *http.Request) {
			var input struct {
				ID string `json:"id"`
			}
			if body(w, r, &input) {
				answer(w, manager.Delete(input.ID))
			}
		},
		"POST /api/environments/end": func(w http.ResponseWriter, r *http.Request) {
			var input struct {
				Ticket string `json:"ticket"`
			}
			if body(w, r, &input) {
				answer(w, manager.End(input.Ticket))
			}
		},
		"GET /api/projects/environments": func(w http.ResponseWriter, r *http.Request) {
			if key, ok := access(w, r); ok {
				core.WriteJSON(w, http.StatusOK, ProjectAccess{Environments: manager.Access(key)})
			}
		},
		"POST /api/projects/environments": func(w http.ResponseWriter, r *http.Request) {
			key, ok := access(w, r)
			var input ProjectAccess
			if !ok || !body(w, r, &input) {
				return
			}
			if err := manager.SetAccess(key, input.Environments); err != nil {
				answer(w, err)
				return
			}
			core.WriteJSON(w, http.StatusOK, ProjectAccess{Environments: manager.Access(key)})
		},
	}
}
