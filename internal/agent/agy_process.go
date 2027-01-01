// SPDX-License-Identifier: MPL-2.0

package agent

// A chat's Antigravity ACP process is kept between turns, like Claude Code
// (claude_process.go), so the next prompt reuses the warm agy acp subprocess,
// its MCP server, and its initialized ACP session instead of paying cold
// startup on every message.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"1loop/internal/platform"
)

// agyIdleLimit is how long a kept Antigravity ACP process waits for the next turn.
var agyIdleLimit = 10 * time.Minute

type agyParkedProcess struct {
	key                  string
	session              string
	supportsSystemAppend bool
	conn                 *acpConn
	stopProcess          context.CancelFunc
	binding              *todoMCPBinding
	stopMCP              func()
	idle                 *time.Timer
	closeOnce            sync.Once
}

func (p *agyParkedProcess) alive() bool {
	if p == nil || p.conn == nil {
		return false
	}
	select {
	case <-p.conn.readDone:
		return false
	case <-p.conn.procDone:
		return false
	default:
		return true
	}
}

func (p *agyParkedProcess) close(forceKill bool) {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		if p.stopProcess != nil {
			p.stopProcess()
		}
		if p.conn != nil {
			p.conn.close(forceKill)
		}
		if p.stopMCP != nil {
			p.stopMCP()
		}
	})
}

var agyParked = struct {
	sync.Mutex
	byChat map[string]*agyParkedProcess
}{byChat: map[string]*agyParkedProcess{}}

func agyProcessKey(cfg Config, profile, cwd, systemAppend string) string {
	return strings.Join([]string{
		profile,
		cwd,
		cfg.Workspace,
		cfg.MachineID,
		cfg.ApprovalMode,
		systemAppend,
		fmt.Sprintf("%v", cfg.Todo != nil),
		strconv.Itoa(agyCompactLimit(cfg)),
		strings.Join(platform.EnvPairs(cfg.Env), "\x01"),
	}, "\x00")
}

// agyCompactLimit is the context size at which the user wants agy to compact,
// 0 for agy's own default. Unlike Claude Code, which keeps to the model's
// window by itself, it is given one that leaves room in it.
func agyCompactLimit(cfg Config) int {
	return min(CompactLimit(cfg), ModelContextWindow(cfg)*8/10)
}

// takeAgyProcess retrieves a parked process for chat if its key, liveness, and
// session match; any mismatched or dead entry is closed in the background.
func takeAgyProcess(chat, key, wantSession string) *agyParkedProcess {
	if chat == "" {
		return nil
	}
	agyParked.Lock()
	p := agyParked.byChat[chat]
	delete(agyParked.byChat, chat)
	agyParked.Unlock()
	if p == nil {
		return nil
	}
	if p.idle != nil {
		p.idle.Stop()
	}
	if p.key == key && p.alive() && (wantSession == "" || p.session == wantSession) {
		return p
	}
	go p.close(false)
	return nil
}

// parkAgyProcess keeps p for chat's next turn until agyIdleLimit elapses.
func parkAgyProcess(chat string, p *agyParkedProcess) {
	if chat == "" || p == nil || !p.alive() {
		if p != nil {
			go p.close(false)
		}
		return
	}
	agyParked.Lock()
	old := agyParked.byChat[chat]
	agyParked.byChat[chat] = p
	p.idle = time.AfterFunc(agyIdleLimit, func() {
		agyParked.Lock()
		if agyParked.byChat[chat] != p {
			agyParked.Unlock()
			return
		}
		delete(agyParked.byChat, chat)
		agyParked.Unlock()
		p.close(false)
	})
	agyParked.Unlock()
	if old != nil && old != p {
		if old.idle != nil {
			old.idle.Stop()
		}
		go old.close(false)
	}
}

// DropAgyProcess ends a chat's kept Antigravity ACP process.
func DropAgyProcess(chat string) {
	agyParked.Lock()
	p := agyParked.byChat[chat]
	delete(agyParked.byChat, chat)
	agyParked.Unlock()
	if p != nil {
		if p.idle != nil {
			p.idle.Stop()
		}
		go p.close(false)
	}
}

// DropAgyChat ends all kept Antigravity processes for chat id (any version).
func DropAgyChat(id string) {
	agyParked.Lock()
	var chats []string
	for chat := range agyParked.byChat {
		if strings.HasPrefix(chat, id) {
			chats = append(chats, chat)
		}
	}
	agyParked.Unlock()
	for _, chat := range chats {
		DropAgyProcess(chat)
	}
}

// StopEveryAgy ends every kept Antigravity process when 1loop quits.
func StopEveryAgy() {
	agyParked.Lock()
	list := agyParked.byChat
	agyParked.byChat = map[string]*agyParkedProcess{}
	agyParked.Unlock()
	for _, p := range list {
		if p.idle != nil {
			p.idle.Stop()
		}
		p.close(true)
	}
}
