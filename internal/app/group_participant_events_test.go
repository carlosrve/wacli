package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestGroupInfoEventsJournalParticipantChangesWithCanonicalIdentities(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	memberLID := types.NewJID("123", types.HiddenUserServer)
	memberPN := types.NewJID("15550000002", types.DefaultUserServer)
	adminLID := types.NewJID("999", types.HiddenUserServer)
	adminPN := types.NewJID("15550000001", types.DefaultUserServer)
	f.lids[memberLID] = memberPN
	group := types.NewJID("120363000000000002", types.GroupServer)
	ts := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	n, err := a.storeGroupParticipantEvents(context.Background(), &events.GroupInfo{
		JID:        group,
		Sender:     &adminLID,
		SenderPN:   &adminPN,
		Timestamp:  ts,
		JoinReason: "invite",
		Join:       []types.JID{memberLID},
		Promote:    []types.JID{memberLID},
	})
	if err != nil || n != 2 {
		t.Fatalf("stored %d events, err=%v; want 2", n, err)
	}
	// A redelivered notification adds nothing.
	if n, err := a.storeGroupParticipantEvents(context.Background(), &events.GroupInfo{JID: group, Timestamp: ts, Join: []types.JID{memberLID}}); err != nil || n != 0 {
		t.Fatalf("redelivery stored %d, err=%v", n, err)
	}
	got, err := a.db.ListGroupParticipantEvents(store.GroupParticipantEventFilter{GroupJID: group.String()})
	if err != nil || len(got) != 2 {
		t.Fatalf("events = %+v %v", got, err)
	}
	for _, ev := range got {
		if ev.ParticipantJID != memberPN.String() || ev.ActorJID != adminPN.String() {
			t.Fatalf("identities not canonical: %+v", ev)
		}
		if ev.Action == store.GroupParticipantJoin && ev.Reason != "invite" {
			t.Fatalf("join reason lost: %+v", ev)
		}
		if ev.Action == store.GroupParticipantPromote && ev.Reason != "" {
			t.Fatalf("join reason attached to a promotion: %+v", ev)
		}
	}
}

func TestGroupInfoEventsWithoutParticipantChangesStoreNothing(t *testing.T) {
	a := newTestApp(t)
	a.wa = newFakeWA()
	group := types.NewJID("120363000000000002", types.GroupServer)
	name := &types.GroupName{Name: "Renamed"}
	for _, ev := range []*events.GroupInfo{
		nil,
		{JID: group, Timestamp: time.Unix(1_800_000_000, 0), Name: name},
		{JID: types.NewJID("15550000002", types.DefaultUserServer), Timestamp: time.Unix(1_800_000_000, 0), Join: []types.JID{types.NewJID("1", types.DefaultUserServer)}},
		{JID: group, Join: []types.JID{types.NewJID("1", types.DefaultUserServer)}},
	} {
		if n, err := a.storeGroupParticipantEvents(context.Background(), ev); err != nil || n != 0 {
			t.Fatalf("stored %d for %+v, err=%v", n, ev, err)
		}
	}
}

func TestSyncHandlerJournalsGroupParticipantChanges(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	ctx := context.Background()

	var messagesStored atomic.Int64
	var lastEvent atomic.Int64
	handlerID, _ := a.addSyncEventHandler(
		ctx,
		SyncOptions{Mode: SyncModeFollow},
		&messagesStored,
		&lastEvent,
		make(chan struct{}, 1),
		make(chan struct{}, 1),
		make(chan staleReconnectRequest, 1),
		func(string, string) {},
		nil,
		nil,
		&syncPresence{},
		nil,
	)
	defer f.RemoveEventHandler(handlerID)

	member := types.NewJID("15550000002", types.DefaultUserServer)
	f.emit(&events.GroupInfo{JID: testGroupJID, Timestamp: time.Unix(1_800_000_000, 0), Leave: []types.JID{member}})
	got, err := a.db.ListGroupParticipantEvents(store.GroupParticipantEventFilter{GroupJID: testGroupJID.String()})
	if err != nil || len(got) != 1 || got[0].Action != store.GroupParticipantLeave || got[0].ParticipantJID != member.String() {
		t.Fatalf("sync did not journal the leave: %+v %v", got, err)
	}
}
