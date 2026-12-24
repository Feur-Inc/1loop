// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"sync"
	"time"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

// limitsReadTime bounds a read of an account's limits.
const limitsReadTime = 35 * time.Second

// loadAccountLimits shows an account's limits in the model menu: the last
// numbers at once, then fresh ones when those are over a minute old. The
// read belongs to 1loop, not to the menu: closing the menu early does not
// stop it, and opening it again meanwhile waits for the same one. show is
// only called while menu is open; reading says whether a read is under way.
func (ui *desktopUI) loadAccountLimits(menu *sheet, conn agent.Connection, show func(limits agent.AccountLimits, reading bool)) {
	cached, known := ui.accountLimits[conn.ID]
	if known && !ui.limitsStale[conn.ID] && time.Since(cached.Checked) < time.Minute {
		show(cached, false)
		return
	}
	if conn.Provider != "openai" && conn.Provider != "claudecode" && conn.Provider != "antigravity" && conn.Provider != "openrouter" {
		show(agent.AccountLimits{Note: agent.NoLimitsNote}, false)
		return
	}
	if !known {
		cached = agent.AccountLimits{Note: "Loading limits…"}
	}
	show(cached, true)
	ui.readAccountLimits(conn, func(limits agent.AccountLimits) {
		if ui.model.open == menu && !menu.closing {
			show(limits, false)
		}
	})
}

// readAccountLimits reads an account's limits off the interface's thread,
// once at a time for each account, and keeps them; done gets them.
func (ui *desktopUI) readAccountLimits(conn agent.Connection, done func(agent.AccountLimits)) {
	if ui.limitsReads == nil {
		ui.limitsReads = map[string][]func(agent.AccountLimits){}
	}
	waiting, reading := ui.limitsReads[conn.ID]
	ui.limitsReads[conn.ID] = append(waiting, done)
	if reading {
		return
	}
	key := ui.keys[conn.ID]
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, limitsReadTime)
		defer cancel()
		limits, err := ui.backend.ConnectionLimits(ctx, conn, key)
		if err == nil {
			if limits.Checked.IsZero() {
				limits.Checked = time.Now()
			}
			if agent.SubscriptionLimits(conn.Provider) {
				ui.usage.NoteLimits(conn.ID, limits.UsageWindows(), limits.Checked) // the Usage page's pace
			}
		}
		if ui.ctx.Err() != nil {
			return // 1loop is closing
		}
		fyne.Do(func() {
			if err != nil {
				// Keep the last good numbers, with the reason beside them
				// (and their own time: they are not new).
				limits = agent.LimitsAfterError(ui.accountLimits[conn.ID], err)
				if limits.Checked.IsZero() {
					limits.Checked = time.Now()
				}
			}
			ui.keepAccountLimits(conn.ID, limits)
			waiting := ui.limitsReads[conn.ID]
			delete(ui.limitsReads, conn.ID)
			for _, done := range waiting {
				done(limits)
			}
		})
	}()
}

// staleAccountLimits marks an account's limits out of date once a turn has
// used it: the next look at them asks the provider again, showing the old
// figures and their time meanwhile, and nothing is fetched until someone
// looks.
func (ui *desktopUI) staleAccountLimits(connectionID string) {
	if _, ok := ui.accountLimits[connectionID]; ok {
		if ui.limitsStale == nil {
			ui.limitsStale = map[string]bool{}
		}
		ui.limitsStale[connectionID] = true
	}
}

// keepAccountLimits keeps an account's limits as just read.
func (ui *desktopUI) keepAccountLimits(connectionID string, limits agent.AccountLimits) {
	if ui.accountLimits == nil {
		ui.accountLimits = map[string]agent.AccountLimits{}
	}
	ui.accountLimits[connectionID] = limits
	delete(ui.limitsStale, connectionID)
}

// noteLimits reads a subscription's usage windows into the usage ledger, at
// most every interval (agent.App.NoteLimits): after a turn, so the Usage
// page's pace follows the use, and when the page opens. done runs on the
// interface's thread once something was read.
func (ui *desktopUI) noteLimits(connectionID string, every time.Duration, done func()) {
	var conn agent.Connection
	found := false
	for _, candidate := range ui.connectionsList {
		if candidate.ID == connectionID {
			conn, found = candidate, true
		}
	}
	if !found || !agent.SubscriptionLimits(conn.Provider) {
		return
	}
	key := ui.keys[conn.ID]
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 15*time.Second)
		defer cancel()
		limits, ok := ui.backend.NoteLimits(ctx, conn, key, ui.usage, every)
		if !ok {
			return
		}
		fyne.Do(func() {
			ui.keepAccountLimits(conn.ID, limits)
			if done != nil {
				done()
			}
		})
	}()
}

// noteAllLimits reads every subscription's windows not read in the last
// two minutes, and waits for them: the phone's Usage screen then shows
// their pace as it is now. Never on the interface's thread.
func (ui *desktopUI) noteAllLimits(ctx context.Context) {
	var connections []agent.Connection
	keys := map[string]string{}
	fyne.DoAndWait(func() {
		for _, conn := range ui.connectionsList {
			if conn.Enabled && agent.SubscriptionLimits(conn.Provider) {
				connections = append(connections, conn)
				keys[conn.ID] = ui.keys[conn.ID]
			}
		}
	})
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var wait sync.WaitGroup
	for _, conn := range connections {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if limits, ok := ui.backend.NoteLimits(ctx, conn, keys[conn.ID], ui.usage, 2*time.Minute); ok {
				fyne.Do(func() {
					ui.keepAccountLimits(conn.ID, limits)
				})
			}
		}()
	}
	wait.Wait()
}
