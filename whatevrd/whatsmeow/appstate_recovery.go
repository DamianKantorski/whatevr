// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"

	"go.mau.fi/whatsmeow/appstate"
)

// AppStateRecovery, set on Client.AppStateRecovery, fixes a collection whose
// patches stop decoding (mostly a mismatching lthash, upstream #858): a full
// sync first, and if that fails too, a request to the phone for a copy. the
// fatal reset that unlinks every device is never sent from here. the caller
// keeps the step so a restart carries on instead of starting over.
type AppStateRecovery struct {
	LoadStep func(ctx context.Context, name appstate.WAPatchName) (AppStateRecoveryStep, error)
	SaveStep func(ctx context.Context, name appstate.WAPatchName, step AppStateRecoveryStep) error
}

type AppStateRecoveryStep int

const (
	AppStateHealthy AppStateRecoveryStep = iota
	AppStateFullSyncTried
	// the phone was asked and has not answered. nothing more happens until it
	// does or a full sync works, a stuck collection stays here.
	AppStateRecoveryRequested
)

func (cli *Client) recoverAppState(ctx context.Context, name appstate.WAPatchName) {
	r := cli.AppStateRecovery
	// one at a time, the full sync below fails back into here
	cli.appStateRecoveryLock.Lock()
	defer cli.appStateRecoveryLock.Unlock()
	step, err := r.LoadStep(ctx, name)
	if err != nil {
		cli.Log.Errorf("Failed to load app state %s recovery step: %v", name, err)
		return
	}
	switch step {
	case AppStateHealthy:
		// saved first: if the full sync fails the next error has to move on
		if !cli.saveAppStateRecoveryStep(ctx, name, AppStateFullSyncTried) {
			return
		}
		cli.Log.Infof("Recovering app state %s with a full sync", name)
		if err = cli.FetchAppState(ctx, name, true, false); err != nil {
			cli.Log.Warnf("Full sync of app state %s did not recover it: %v", name, err)
		}
	case AppStateFullSyncTried:
		cli.Log.Infof("Recovering app state %s by asking the phone", name)
		if _, err = cli.SendPeerMessage(ctx, BuildAppStateRecoveryRequest(name)); err != nil {
			cli.Log.Warnf("Failed to ask the phone to recover app state %s: %v", name, err)
			return
		}
		cli.saveAppStateRecoveryStep(ctx, name, AppStateRecoveryRequested)
	case AppStateRecoveryRequested:
		cli.Log.Debugf("App state %s still waits on the phone", name)
	}
}

// markAppStateHealthy runs after a full sync or a recovery from the phone
// went through. it skips the recovery lock, the full sync above holds it.
func (cli *Client) markAppStateHealthy(ctx context.Context, name appstate.WAPatchName) {
	if cli.AppStateRecovery == nil {
		return
	}
	step, err := cli.AppStateRecovery.LoadStep(ctx, name)
	if err != nil {
		cli.Log.Errorf("Failed to load app state %s recovery step: %v", name, err)
	} else if step != AppStateHealthy && cli.saveAppStateRecoveryStep(ctx, name, AppStateHealthy) {
		cli.Log.Infof("App state %s recovered", name)
	}
}

func (cli *Client) saveAppStateRecoveryStep(ctx context.Context, name appstate.WAPatchName, step AppStateRecoveryStep) bool {
	if err := cli.AppStateRecovery.SaveStep(ctx, name, step); err != nil {
		cli.Log.Errorf("Failed to save app state %s recovery step: %v", name, err)
		return false
	}
	return true
}
