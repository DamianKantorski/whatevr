// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"errors"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waServerSync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waSyncdSnapshotRecovery"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// versionLog records the order app state handover and version saves happen in.
type versionLog struct {
	store.NoopStore
	mu    sync.Mutex
	steps []string
}

func (v *versionLog) add(step string) {
	v.mu.Lock()
	v.steps = append(v.steps, step)
	v.mu.Unlock()
}

func (v *versionLog) PutAppStateVersion(context.Context, string, uint64, [128]byte) error {
	v.add("save")
	return nil
}

func (v *versionLog) DeleteAppStateVersion(context.Context, string) error {
	v.add("reset")
	return nil
}

func (v *versionLog) GetAppStateSyncKey(context.Context, []byte) (*store.AppStateSyncKey, error) {
	return &store.AppStateSyncKey{Data: make([]byte, 32)}, nil
}

func mutationsClient(t *testing.T) (*Client, *versionLog) {
	t.Helper()
	own := guardOwnPN
	dev := &store.Device{ID: &own, LID: guardOwnLID}
	log := &versionLog{}
	dev.SetAllStores(&store.NoopStore{})
	dev.AppState, dev.AppStateKeys = log, log
	return NewClient(dev, waLog.Noop), log
}

var pinTarget = types.NewJID("15550001111", types.DefaultUserServer)

func pinPatch(t *testing.T, cli *Client) *appstate.PatchList {
	t.Helper()
	raw, err := cli.appStateProc.EncodePatch(t.Context(), []byte("key"), appstate.HashState{}, appstate.BuildPin(pinTarget, true))
	if err != nil {
		t.Fatal(err)
	}
	var patch waServerSync.SyncdPatch
	if err := proto.Unmarshal(raw, &patch); err != nil {
		t.Fatal(err)
	}
	patch.Version = &waServerSync.SyncdVersion{Version: proto.Uint64(1)}
	return &appstate.PatchList{Name: appstate.WAPatchRegularLow, Patches: []*waServerSync.SyncdPatch{&patch}}
}

func TestAppStateMutationsAreHandedOverBeforeTheVersionIsSaved(t *testing.T) {
	cli, log := mutationsClient(t)
	cli.AppStateMutationsHandler = func(_ context.Context, name appstate.WAPatchName, version uint64, mutations []appstate.Mutation, snapshot bool) error {
		if name != appstate.WAPatchRegularLow || version != 1 || snapshot || len(mutations) != 1 ||
			mutations[0].Index[0] != appstate.IndexPin || mutations[0].Index[1] != pinTarget.String() {
			t.Errorf("handed over %s v%d snapshot=%v %+v", name, version, snapshot, mutations)
		}
		log.add("handover")
		return nil
	}
	if _, _, err := cli.appStateProc.DecodePatches(t.Context(), pinPatch(t, cli), appstate.HashState{}, true); err != nil {
		t.Fatal(err)
	}
	if len(log.steps) != 2 || log.steps[0] != "handover" || log.steps[1] != "save" {
		t.Fatalf("steps %v", log.steps)
	}
}

func TestRefusedAppStateMutationsLeaveTheVersionAndRecoveryAlone(t *testing.T) {
	cli, log := mutationsClient(t)
	refused := errors.New("disk full")
	cli.AppStateMutationsHandler = func(context.Context, appstate.WAPatchName, uint64, []appstate.Mutation, bool) error {
		return refused
	}
	steps := &recoverySteps{steps: map[appstate.WAPatchName]AppStateRecoveryStep{}, saved: make(chan AppStateRecoveryStep, 8)}
	cli.AppStateRecovery = steps.recovery()
	var syncErrors int
	cli.AddEventHandler(func(evt any) {
		if _, ok := evt.(*events.AppStateSyncError); ok {
			syncErrors++
		}
	})

	_, err := cli.applyAppStatePatches(t.Context(), appstate.WAPatchRegularLow, appstate.HashState{}, pinPatch(t, cli), false, nil)
	if !errors.Is(err, appstate.ErrMutationsHandler) || !errors.Is(err, refused) {
		t.Fatalf("got %v", err)
	}
	if len(log.steps) != 0 {
		t.Fatalf("the version moved: %v", log.steps)
	}
	if syncErrors != 0 || len(steps.saved) != 0 {
		t.Fatalf("a refused handover was treated as a broken collection: %d errors, %d recovery steps", syncErrors, len(steps.saved))
	}
}

func TestAppStateRecoverySnapshotIsHandedOverFirst(t *testing.T) {
	cli, log := mutationsClient(t)
	recovery := &waSyncdSnapshotRecovery.SyncdSnapshotRecovery{
		Version:          &waSyncdSnapshotRecovery.SyncdVersion{Version: proto.Uint64(9)},
		CollectionName:   proto.String(string(appstate.WAPatchRegularLow)),
		CollectionLthash: make([]byte, 128),
		MutationRecords: []*waSyncdSnapshotRecovery.SyncdPlainTextRecord{{
			KeyID: []byte("key"),
			Mac:   make([]byte, 32),
			Value: &waSyncAction.SyncActionData{
				Index:   []byte(`["pin_v1","` + pinTarget.String() + `"]`),
				Value:   &waSyncAction.SyncActionValue{PinAction: &waSyncAction.PinAction{Pinned: proto.Bool(true)}},
				Version: proto.Int32(5),
			},
		}},
	}
	var handed int
	cli.AppStateMutationsHandler = func(_ context.Context, name appstate.WAPatchName, version uint64, mutations []appstate.Mutation, snapshot bool) error {
		if version != 9 || !snapshot || len(mutations) != 1 {
			t.Errorf("handed over v%d snapshot=%v %d mutations", version, snapshot, len(mutations))
		}
		handed++
		log.add("handover")
		return errors.New("not now")
	}
	if _, err := cli.appStateProc.ProcessRecovery(t.Context(), recovery); !errors.Is(err, appstate.ErrMutationsHandler) {
		t.Fatalf("got %v", err)
	}
	if handed != 1 || len(log.steps) != 1 {
		t.Fatalf("the recovery touched the version after a refused handover: %v", log.steps)
	}
}
