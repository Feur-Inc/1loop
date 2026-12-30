// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Leader runs the transfers this device leads, one after the other, and
// keeps where each is for whoever shows them.
type Leader struct {
	mu        sync.Mutex
	line      sync.Mutex // the transfer that runs
	transfers []*Transfer
}

// Start runs transfers in this order; one that fails does not stop the
// others. done, if any, is told of each.
func (leader *Leader) Start(ctx context.Context, transfers []*Transfer, done func(*Transfer, error)) {
	leader.mu.Lock()
	for _, transfer := range transfers {
		transfer.phase(PhaseQueued)
		transfer.update(func(state *Progress) { state.Cancel = true })
	}
	leader.transfers = append(leader.transfers, transfers...)
	leader.mu.Unlock()
	go func() {
		for _, transfer := range transfers {
			leader.line.Lock()
			err := transfer.Run(ctx)
			leader.line.Unlock()
			if done != nil {
				done(transfer, err)
			}
		}
	}()
}

// Add shows a transfer taken up again (Local.Resume).
func (leader *Leader) Add(transfer *Transfer) {
	leader.mu.Lock()
	defer leader.mu.Unlock()
	leader.transfers = append(leader.transfers, transfer)
}

// Progress is where each transfer is, in order.
func (leader *Leader) Progress() []Progress {
	leader.mu.Lock()
	transfers := slices.Clone(leader.transfers)
	leader.mu.Unlock()
	states := make([]Progress, 0, len(transfers))
	for _, transfer := range transfers {
		states = append(states, transfer.Progress())
	}
	return states
}

// Transfer is the one with this ID, nil if there is none.
func (leader *Leader) Transfer(id string) *Transfer {
	leader.mu.Lock()
	defer leader.mu.Unlock()
	for _, transfer := range leader.transfers {
		if transfer.ID() == id {
			return transfer
		}
	}
	return nil
}

// Dismiss forgets the transfers that are over: those of ids, or all.
func (leader *Leader) Dismiss(ids ...string) {
	leader.mu.Lock()
	defer leader.mu.Unlock()
	leader.transfers = slices.DeleteFunc(leader.transfers, func(transfer *Transfer) bool {
		state := transfer.Progress()
		return state.Finished() && (len(ids) == 0 || slices.Contains(ids, state.ID))
	})
}

// Busy says whether a transfer still needs this device.
func (leader *Leader) Busy() bool {
	return slices.ContainsFunc(leader.Progress(), func(state Progress) bool { return !state.Finished() })
}

// Overall is several transfers as one: how much is done, what goes on, and
// the seconds left, -1 unknown.
func Overall(states []Progress) (part float64, current Progress, left int) {
	left = -1
	var weights, done float64
	for _, state := range states {
		weight := float64(state.Total) + 1<<20
		weights += weight
		done += weight * state.Part()
		if !state.Finished() && state.Phase != PhaseQueued && current.ID == "" {
			current, left = state, state.Left
		}
	}
	if weights > 0 {
		part = done / weights
	}
	return part, current, left
}

// Elapsed is how long the transfer took or has been going.
func (transfer *Transfer) Elapsed() time.Duration {
	transfer.mu.Lock()
	defer transfer.mu.Unlock()
	if transfer.started.IsZero() {
		return 0
	}
	return time.Since(transfer.started)
}
