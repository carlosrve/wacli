package store

import (
	"testing"
	"time"
)

const (
	participantEventGroup = "120363000000000002@g.us"
	participantEventAdmin = "15550000001@s.whatsapp.net"
	participantEventUser  = "15550000002@s.whatsapp.net"
)

func participantRoles(t *testing.T, d *DB, group string) map[string]string {
	t.Helper()
	ps, err := d.ListGroupParticipants(group)
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, p := range ps {
		roles[p.UserJID] = p.Role
	}
	return roles
}

func recordParticipantEvent(t *testing.T, d *DB, action, user string, ts time.Time) bool {
	t.Helper()
	isNew, err := d.RecordGroupParticipantEvent(GroupParticipantEvent{
		GroupJID:       participantEventGroup,
		ParticipantJID: user,
		Action:         action,
		ActorJID:       participantEventAdmin,
		Timestamp:      ts,
	})
	if err != nil {
		t.Fatalf("record %s %s: %v", action, user, err)
	}
	return isNew
}

func TestGroupParticipantEventsApplyToSnapshot(t *testing.T) {
	d := openTestDB(t)
	snapshotAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	setNowUTC(t, snapshotAt)
	if err := d.UpsertGroup(participantEventGroup, "Team", participantEventAdmin, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceGroupParticipants(participantEventGroup, []GroupParticipant{{UserJID: participantEventAdmin, Role: "superadmin"}}); err != nil {
		t.Fatal(err)
	}
	later := snapshotAt.Add(time.Minute)

	if !recordParticipantEvent(t, d, GroupParticipantJoin, participantEventUser, later) {
		t.Fatal("first join was not new")
	}
	if got := participantRoles(t, d, participantEventGroup)[participantEventUser]; got != "member" {
		t.Fatalf("after join role = %q, want member", got)
	}
	recordParticipantEvent(t, d, GroupParticipantPromote, participantEventUser, later.Add(time.Minute))
	if got := participantRoles(t, d, participantEventGroup)[participantEventUser]; got != "admin" {
		t.Fatalf("after promote role = %q, want admin", got)
	}
	// Promoting the creator never downgrades them to admin.
	recordParticipantEvent(t, d, GroupParticipantPromote, participantEventAdmin, later.Add(time.Minute))
	if got := participantRoles(t, d, participantEventGroup)[participantEventAdmin]; got != "superadmin" {
		t.Fatalf("creator role = %q, want superadmin", got)
	}
	recordParticipantEvent(t, d, GroupParticipantDemote, participantEventUser, later.Add(2*time.Minute))
	if got := participantRoles(t, d, participantEventGroup)[participantEventUser]; got != "member" {
		t.Fatalf("after demote role = %q, want member", got)
	}
	recordParticipantEvent(t, d, GroupParticipantLeave, participantEventUser, later.Add(3*time.Minute))
	if _, ok := participantRoles(t, d, participantEventGroup)[participantEventUser]; ok {
		t.Fatal("leave did not remove the participant")
	}
}

func TestGroupParticipantEventsNeverOverrideANewerSnapshot(t *testing.T) {
	d := openTestDB(t)
	snapshotAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	setNowUTC(t, snapshotAt)
	if err := d.UpsertGroup(participantEventGroup, "Team", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceGroupParticipants(participantEventGroup, []GroupParticipant{{UserJID: participantEventUser, Role: "admin"}}); err != nil {
		t.Fatal(err)
	}
	// Offline backlog replayed after a refresh: both events predate it.
	earlier := snapshotAt.Add(-time.Hour)
	recordParticipantEvent(t, d, GroupParticipantDemote, participantEventUser, earlier)
	recordParticipantEvent(t, d, GroupParticipantLeave, participantEventUser, earlier.Add(time.Minute))
	if got := participantRoles(t, d, participantEventGroup)[participantEventUser]; got != "admin" {
		t.Fatalf("an older event changed the newer snapshot: role = %q", got)
	}
	events, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup})
	if err != nil || len(events) != 2 {
		t.Fatalf("older events must still be journaled: %+v %v", events, err)
	}
}

func TestGroupParticipantEventsJournalUnknownGroupsWithoutSnapshotRows(t *testing.T) {
	d := openTestDB(t)
	recordParticipantEvent(t, d, GroupParticipantJoin, participantEventUser, time.Unix(1_800_000_000, 0))
	if roles := participantRoles(t, d, participantEventGroup); len(roles) != 0 {
		t.Fatalf("an unknown group got snapshot rows: %v", roles)
	}
	events, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup})
	if err != nil || len(events) != 1 {
		t.Fatalf("event not journaled: %+v %v", events, err)
	}
}

func TestGroupParticipantEventsDeduplicateRedelivery(t *testing.T) {
	d := openTestDB(t)
	ts := time.Unix(1_800_000_000, 0)
	if !recordParticipantEvent(t, d, GroupParticipantJoin, participantEventUser, ts) {
		t.Fatal("first delivery was not new")
	}
	if recordParticipantEvent(t, d, GroupParticipantJoin, participantEventUser, ts) {
		t.Fatal("redelivery was recorded twice")
	}
	events, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup})
	if err != nil || len(events) != 1 {
		t.Fatalf("events = %+v %v", events, err)
	}
}

func TestListGroupParticipantEventsFiltersAndOrders(t *testing.T) {
	d := openTestDB(t)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	recordParticipantEvent(t, d, GroupParticipantJoin, participantEventUser, base)
	recordParticipantEvent(t, d, GroupParticipantPromote, participantEventUser, base.Add(time.Hour))
	recordParticipantEvent(t, d, GroupParticipantLeave, participantEventUser, base.Add(2*time.Hour))
	if _, err := d.RecordGroupParticipantEvent(GroupParticipantEvent{GroupJID: "120363000000000003@g.us", ParticipantJID: participantEventUser, Action: GroupParticipantJoin, Timestamp: base}); err != nil {
		t.Fatal(err)
	}

	all, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Action != GroupParticipantLeave || all[2].Action != GroupParticipantJoin {
		t.Fatalf("want this group's events newest first, got %+v", all)
	}
	if all[0].ActorJID != participantEventAdmin || !all[0].Timestamp.Equal(base.Add(2*time.Hour)) || all[0].RecordedAt.IsZero() {
		t.Fatalf("event fields not kept: %+v", all[0])
	}
	since, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup, Since: base.Add(time.Hour)})
	if err != nil || len(since) != 2 {
		t.Fatalf("since = %+v %v", since, err)
	}
	limited, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup, Limit: 1})
	if err != nil || len(limited) != 1 || limited[0].Action != GroupParticipantLeave {
		t.Fatalf("limit = %+v %v", limited, err)
	}
}

func TestRecordGroupParticipantEventValidates(t *testing.T) {
	d := openTestDB(t)
	ts := time.Unix(1_800_000_000, 0)
	for name, ev := range map[string]GroupParticipantEvent{
		"user chat":      {GroupJID: participantEventUser, ParticipantJID: participantEventUser, Action: GroupParticipantJoin, Timestamp: ts},
		"no participant": {GroupJID: participantEventGroup, Action: GroupParticipantJoin, Timestamp: ts},
		"unknown action": {GroupJID: participantEventGroup, ParticipantJID: participantEventUser, Action: "kick", Timestamp: ts},
		"no timestamp":   {GroupJID: participantEventGroup, ParticipantJID: participantEventUser, Action: GroupParticipantJoin},
	} {
		if _, err := d.RecordGroupParticipantEvent(ev); err == nil {
			t.Errorf("%s: accepted %+v", name, ev)
		}
	}
}

func TestGroupParticipantEventsFollowIdentityMigrationAndCleanup(t *testing.T) {
	d := openTestDB(t)
	if err := d.UpsertChatMetadata(participantEventGroup, "group", "Team"); err != nil {
		t.Fatal(err)
	}
	ts := time.Unix(1_800_000_000, 0)
	if _, err := d.RecordGroupParticipantEvent(GroupParticipantEvent{GroupJID: participantEventGroup, ParticipantJID: "123@lid", ActorJID: "999@lid", Action: GroupParticipantJoin, Timestamp: ts}); err != nil {
		t.Fatal(err)
	}
	// The same event already stored under the phone identity collapses into one row.
	if _, err := d.RecordGroupParticipantEvent(GroupParticipantEvent{GroupJID: participantEventGroup, ParticipantJID: participantEventUser, Action: GroupParticipantJoin, Timestamp: ts}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RecordGroupParticipantEvent(GroupParticipantEvent{GroupJID: participantEventGroup, ParticipantJID: "123@lid", ActorJID: "999@lid", Action: GroupParticipantPromote, Timestamp: ts}); err != nil {
		t.Fatal(err)
	}
	lids, err := d.HistoricalLIDJIDs()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, l := range lids {
		found[l] = true
	}
	if !found["123@lid"] || !found["999@lid"] {
		t.Fatalf("journal identities not offered for migration: %v", lids)
	}
	if err := d.MigrateLIDToPN("123@lid", participantEventUser); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN("999@lid", participantEventAdmin); err != nil {
		t.Fatal(err)
	}
	events, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("want the duplicate join merged, got %+v", events)
	}
	for _, ev := range events {
		if ev.ParticipantJID != participantEventUser {
			t.Fatalf("participant not migrated: %+v", ev)
		}
		if ev.Action == GroupParticipantPromote && ev.ActorJID != participantEventAdmin {
			t.Fatalf("actor not migrated: %+v", ev)
		}
	}
	if _, err := d.sql.Exec(`DELETE FROM chats WHERE jid = ?`, participantEventGroup); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.sql.QueryRow(`SELECT count(*) FROM group_participant_events`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("events outlived the group's chat: %d %v", n, err)
	}
}

func TestListGroupParticipantEventsBeforeMigration(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.sql.Exec(`DROP TABLE group_participant_events`); err != nil {
		t.Fatal(err)
	}
	events, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup})
	if err != nil || len(events) != 0 {
		t.Fatalf("legacy read = %+v %v", events, err)
	}
}

func setNowUTC(t *testing.T, at time.Time) {
	t.Helper()
	old := nowUTC
	nowUTC = func() time.Time { return at }
	t.Cleanup(func() { nowUTC = old })
}
