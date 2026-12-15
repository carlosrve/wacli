package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
)

func TestGroupsEventsCommandReadsTheJournalOffline(t *testing.T) {
	storeDir := t.TempDir()
	db, err := store.Open(filepath.Join(storeDir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	gid := "120363000000000002@g.us"
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i, action := range []string{store.GroupParticipantJoin, store.GroupParticipantPromote, store.GroupParticipantLeave} {
		if _, err := db.RecordGroupParticipantEvent(store.GroupParticipantEvent{
			GroupJID:       gid,
			ParticipantJID: "15550000002@s.whatsapp.net",
			ActorJID:       "15550000001@s.whatsapp.net",
			Action:         action,
			Reason:         map[bool]string{true: "invite"}[action == store.GroupParticipantJoin],
			Timestamp:      base.Add(time.Duration(i) * time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// --read-only proves the command neither locks nor connects.
	cmd := newGroupsEventsCmd(&rootFlags{storeDir: storeDir, readOnly: true, asJSON: true})
	cmd.SetArgs([]string{"--jid", gid, "--since", "2026-12-01T10:00:00Z", "--limit", "5"})
	stdout := captureRootStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("execute: %v", err)
		}
	})
	var res struct {
		Success bool                          `json:"success"`
		Data    []store.GroupParticipantEvent `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("unmarshal %q: %v", stdout, err)
	}
	if !res.Success || len(res.Data) != 2 || res.Data[0].Action != store.GroupParticipantLeave || res.Data[1].Action != store.GroupParticipantPromote {
		t.Fatalf("want leave then promote, got %+v", res)
	}

	cmd = newGroupsEventsCmd(&rootFlags{storeDir: storeDir, readOnly: true})
	cmd.SetArgs([]string{"--jid", gid})
	stdout = captureRootStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("execute: %v", err)
		}
	})
	for _, want := range []string{"ACTION", "join", "promote", "leave", "invite", "15550000001@s.whatsapp.net"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("table output lacks %q:\n%s", want, stdout)
		}
	}
}

func TestGroupsEventsCommandValidatesFlags(t *testing.T) {
	for name, args := range map[string][]string{
		"missing jid": {},
		"user jid":    {"--jid", "15550000002@s.whatsapp.net"},
		"bad since":   {"--jid", "120363000000000002@g.us", "--since", "yesterday"},
		"bad limit":   {"--jid", "120363000000000002@g.us", "--limit", "-1"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := newGroupsEventsCmd(&rootFlags{storeDir: t.TempDir(), readOnly: true})
			cmd.SetArgs(args)
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			if err := cmd.Execute(); err == nil {
				t.Fatalf("accepted %v", args)
			}
		})
	}
}
