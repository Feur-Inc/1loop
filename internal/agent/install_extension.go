// SPDX-License-Identifier: MPL-2.0

package agent

// install_extension of the settings tool: the agent of an "Install … with an
// agent" chat (extensions/agent_install.go) hands over the folder it made.
// The user approves what it holds, whatever the approval mode, since an
// extension outlives the chat; its MCP servers are then started once, so
// that the agent knows whether they work.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"1loop/internal/extensions"
)

func (backend *App) installExtension(ctx context.Context, folder, repo string, begin func(), emit emitter) (string, error) {
	cfg, _ := ctx.Value(configContextKey{}).(Config)
	if cfg.Settings == nil || cfg.MachineID != "" {
		return "", fmt.Errorf("Extensions cannot be installed from this chat")
	}
	folder, err := WorkspacePath(cfg.Workspace, strings.TrimSpace(folder))
	if err != nil {
		return "", fmt.Errorf("key must be the extension's folder, in this project: %w", err)
	}
	if !isDir(folder) {
		return "", fmt.Errorf("%s is not a folder", folder)
	}
	plan, err := extensions.PrepareFolder(ctx, folder, strings.TrimSpace(repo))
	if err != nil {
		return "", err
	}
	if !backend.askApproval(ctx, emit, "Install this extension in 1loop?", plan.Summary()) {
		extensions.Discard(plan.ID)
		return "", fmt.Errorf("The user refused the installation")
	}
	begin()
	_, err = extensions.Install(ctx, plan.ID, nil)
	if err != nil && !errors.Is(err, extensions.ErrIncomplete) {
		return "", err
	}
	if cfg.Settings.ExtensionsChanged != nil {
		cfg.Settings.ExtensionsChanged()
	}
	var report strings.Builder
	report.WriteString("Installed and enabled in 1loop.")
	if err != nil {
		report.WriteString(" " + err.Error())
	}
	for _, skill := range plan.Skills {
		report.WriteString("\nSkill " + skill.Name)
	}
	ids := map[string]bool{}
	for _, plugin := range plan.Plugins {
		ids[plugin.ID] = true
		fmt.Fprintf(&report, "\nPlugin %s: %d skills, %d MCP servers, %d hooks", plugin.Name, len(plugin.Skills), len(plugin.MCP), len(plugin.Hooks))
	}
	var servers []extensions.MCPServer
	for _, server := range extensions.Enabled().MCP {
		if ids[server.Plugin] {
			extensions.Servers.Forget(server.Name) // one of the version before
			servers = append(servers, server)
		}
	}
	check, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for _, status := range extensions.Servers.Status(check, servers, mcpDir(cfg)) {
		if status.Error != "" {
			fmt.Fprintf(&report, "\nMCP server %s does not start: %s", status.Name, status.Error)
		} else {
			fmt.Fprintf(&report, "\nMCP server %s works: %d tools", status.Name, len(status.Tools))
		}
	}
	return report.String(), nil
}
