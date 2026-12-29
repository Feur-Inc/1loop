// SPDX-License-Identifier: MPL-2.0

package agent

// Antigravity's context window by category. agy acp only gives a total: its
// /context, which has the categories, opens in its own terminal only. But agy
// saves that count with every model call, in the conversation's database, and
// 1loop reads it there. Nothing is sent to a model, and nothing is written.

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// agyCategories are agy's kinds of tokens under the ids and names the other
// harnesses' breakdowns use. One that is not here keeps agy's own name.
var agyCategories = map[uint64]ContextCategory{
	1: {ID: "system_prompt", Name: "System prompt"},
	2: {ID: "system_tools", Name: "System tools"},
	3: {ID: "memory_files", Name: "Rules"},
	4: {ID: "mcp_tools", Name: "MCP tools"},
	5: {ID: "skills", Name: "Skills"},
	6: {ID: "custom_agents", Name: "Subagents"},
	7: {ID: "messages", Name: "Messages"},
}

var errAgyContext = errors.New("agy saved no context breakdown")

// agyContextUsage is the window by category of an Antigravity session whose
// last model call used this many tokens. It fails when agy has not saved a
// breakdown, or saves it in another way than 1.6 does: the total is then all
// there is to show.
// tools are the session's MCP tools (listAgyTools).
func agyContextUsage(ctx context.Context, cfg Config, session string, used int, tools []ContextTool) (ContextUsage, error) {
	dir, err := agyGeminiDir()
	if err != nil {
		return ContextUsage{}, err
	}
	if session == "" || session != filepath.Base(session) {
		return ContextUsage{}, errAgyContext
	}
	path := filepath.ToSlash(filepath.Join(dir, "antigravity-cli", "conversations", session+".db"))
	if !strings.HasPrefix(path, "/") { // C:/…
		path = "/" + path
	}
	source := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(500)"}
	db, err := sql.Open("sqlite", source.String())
	if err != nil {
		return ContextUsage{}, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var call []byte
	if err := db.QueryRowContext(ctx, "SELECT data FROM gen_metadata ORDER BY idx DESC LIMIT 1").Scan(&call); err != nil {
		return ContextUsage{}, err
	}
	usage, err := parseAgyContext(call)
	if err != nil {
		return ContextUsage{}, err
	}
	usage.scale(used)
	usage.Provider, usage.Window = cfg.Provider, ModelContextWindow(cfg)
	if usage.Window <= 0 {
		return ContextUsage{}, errors.New("the model's context window is unknown")
	}
	usage.Categories = append(usage.Categories, ContextCategory{"free_space", "Free space", max(0, usage.Window-usage.Used), "free"})
	if usage.MCPTools = tools; len(usage.MCPTools) > 0 {
		schemas := 0
		for _, tool := range usage.MCPTools {
			schemas += tool.Tokens
		}
		usage.Categories = append(usage.Categories, ContextCategory{"mcp_tools_deferred", "MCP tools (deferred)", schemas, "deferred"})
	}
	return usage, nil
}

// agyToolList is a turn's MCP tools, listed apart from the turn: with the
// GitHub connector, that may ask GitHub, which can take half a minute.
type agyToolList struct {
	local []ContextTool // those 1loop knows without asking a server
	tools []ContextTool // all, once done
	done  chan struct{}
}

func listAgyTools(cfg Config) *agyToolList {
	local := cfg
	local.localTools = true
	listing := &agyToolList{local: agyMCPTools(local), done: make(chan struct{})}
	go func() {
		defer close(listing.done)
		listing.tools = agyMCPTools(cfg)
	}()
	return listing
}

// take is the list, or its local part while a server does not answer: the
// turn waits for neither.
func (listing *agyToolList) take() []ContextTool {
	select {
	case <-listing.done:
		return listing.tools
	case <-time.After(50 * time.Millisecond):
		return listing.local
	}
}

// agyMCPTools are the tools of 1loop's MCP server, the only one an
// Antigravity session gets, with the size of their schemas. None is in the
// window: agy tells the model which servers there are, and the model reads a
// tool's schema when it needs it.
func agyMCPTools(cfg Config) []ContextTool {
	var tools []ContextTool
	for _, tool := range claudeMCPToolList(claudeMCPWithRules(cfg, claudeMCPDefinitions(cfg))) {
		definition := tool.(map[string]any)
		name, _ := definition["name"].(string)
		tools = append(tools, ContextTool{Name: "mcp__1loop_todo__" + name, Server: "1loop_todo", Tokens: schemaTokens([]map[string]any{definition})})
	}
	slices.SortFunc(tools, func(a, b ContextTool) int { return strings.Compare(a.Name, b.Name) })
	return tools
}

// scale brings estimated categories to the tokens the model really counted.
// agy's estimate is well above that count in a short chat, and below it in a
// long one. The rounding goes to the first row, the messages.
func (usage *ContextUsage) scale(used int) {
	rest := used
	for i := range usage.Categories {
		category := &usage.Categories[i]
		category.Tokens = int(int64(category.Tokens) * int64(used) / int64(usage.Used))
		rest -= category.Tokens
	}
	usage.Categories[0].Tokens += rest
	usage.Used = used
}

// parseAgyContext reads the breakdown in a model call's metadata, a protobuf
// message: field 1 (the call), 9 (its request), 10 (its context window), 3
// (the breakdown). That holds groups (1), each with a name (1), a kind (2), a
// size (4) and its parts (5), each with a name (1): for the tools, one part a
// tool.
func parseAgyContext(call []byte) (ContextUsage, error) {
	breakdown := call
	for _, number := range []uint64{1, 9, 10, 3} {
		var inner []byte
		if !protoFields(breakdown, func(field, _ uint64, data []byte) {
			if field == number && data != nil {
				inner = data
			}
		}) || inner == nil {
			return ContextUsage{}, errAgyContext
		}
		breakdown = inner
	}
	var usage ContextUsage
	valid := protoFields(breakdown, func(field, _ uint64, group []byte) {
		if field != 1 || group == nil {
			return
		}
		var name string
		var parts []string
		var kind, tokens uint64
		protoFields(group, func(field, value uint64, data []byte) {
			switch field {
			case 1:
				name = string(data)
			case 2:
				kind = value
			case 4:
				tokens = value
			case 5:
				protoFields(data, func(field, _ uint64, data []byte) {
					if field == 1 {
						parts = append(parts, string(data))
					}
				})
			}
		})
		if tokens == 0 || tokens > 1<<31-1 {
			return
		}
		category, known := agyCategories[kind]
		switch {
		case known:
		case slices.Contains(parts, "acp_system_prompt"): // what 1loop adds to agy's instructions
			category = ContextCategory{ID: "client_instructions", Name: "1loop instructions"}
		default:
			category = ContextCategory{ID: strings.ReplaceAll(strings.ToLower(name), " ", "_"), Name: name}
		}
		if category.ID == "system_tools" {
			// Some sessions declare the MCP tools here too: they have their list.
			usage.AgyTools = slices.DeleteFunc(parts, func(name string) bool { return strings.HasPrefix(name, "mcp_") })
			slices.Sort(usage.AgyTools)
		}
		category.Tokens, category.Kind = int(tokens), "used"
		usage.Used += category.Tokens
		usage.Categories = append(usage.Categories, category)
	})
	if !valid || usage.Used == 0 {
		return ContextUsage{}, errAgyContext
	}
	sortContextCategories(usage.Categories)
	return usage, nil
}

// protoFields calls each with the fields of a protobuf message, in order:
// value for a number, data (never nil) for a text or an inner message. It
// reports whether the message was well formed to its end.
func protoFields(message []byte, each func(field, value uint64, data []byte)) bool {
	for len(message) > 0 {
		tag, n := binary.Uvarint(message)
		if n <= 0 || tag>>3 == 0 {
			return false
		}
		message = message[n:]
		size := uint64(0)
		switch tag & 7 {
		case 0:
			value, n := binary.Uvarint(message)
			if n <= 0 {
				return false
			}
			message = message[n:]
			each(tag>>3, value, nil)
			continue
		case 1:
			size = 8
		case 5:
			size = 4
		case 2:
			if size, n = binary.Uvarint(message); n <= 0 {
				return false
			}
			message = message[n:]
		default:
			return false
		}
		if size > uint64(len(message)) {
			return false
		}
		if tag&7 == 2 {
			each(tag>>3, 0, message[:size:size])
		}
		message = message[size:]
	}
	return true
}
