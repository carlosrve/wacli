package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Participant change actions, as WhatsApp reports them in group notifications.
const (
	GroupParticipantJoin    = "join"
	GroupParticipantLeave   = "leave"
	GroupParticipantPromote = "promote"
	GroupParticipantDemote  = "demote"
)

// GroupParticipantEvent is one observed membership change in a group: who
// joined, left, or had their admin role changed, by whom, and when.
type GroupParticipantEvent struct {
	ID             int64     `json:"id"`
	GroupJID       string    `json:"group_jid"`
	ParticipantJID string    `json:"participant_jid"`
	Action         string    `json:"action"`
	ActorJID       string    `json:"actor_jid,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	Timestamp      time.Time `json:"ts"`
	RecordedAt     time.Time `json:"recorded_at"`
}

// GroupParticipantEventFilter selects events for one group. A zero Since
// keeps every event; Limit <= 0 keeps every match.
type GroupParticipantEventFilter struct {
	GroupJID string
	Since    time.Time
	Limit    int
}

func migrateGroupParticipantEvents(d *DB) error {
	if _, err := d.sql.Exec(`CREATE TABLE IF NOT EXISTS group_participant_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		group_jid TEXT NOT NULL,
		participant_jid TEXT NOT NULL,
		action TEXT NOT NULL CHECK (action IN ('join', 'leave', 'promote', 'demote')),
		actor_jid TEXT NOT NULL DEFAULT '',
		reason TEXT NOT NULL DEFAULT '',
		ts INTEGER NOT NULL,
		recorded_at INTEGER NOT NULL,
		UNIQUE (group_jid, participant_jid, action, ts)
	)`); err != nil {
		return err
	}
	if _, err := d.sql.Exec(`CREATE INDEX IF NOT EXISTS idx_group_participant_events_group_ts
		ON group_participant_events(group_jid, ts)`); err != nil {
		return err
	}
	// The journal lives as long as the group's local data: deleting the group
	// or its chat (groups prune, chats cleanup) removes its events too.
	for _, table := range []string{"groups", "chats"} {
		exists, err := d.tableExists(table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if _, err := d.sql.Exec(fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS group_participant_events_%s_delete AFTER DELETE ON %s BEGIN
			DELETE FROM group_participant_events WHERE group_jid = old.jid; END`, table, table)); err != nil {
			return err
		}
	}
	return nil
}

func validGroupParticipantAction(action string) bool {
	switch action {
	case GroupParticipantJoin, GroupParticipantLeave, GroupParticipantPromote, GroupParticipantDemote:
		return true
	}
	return false
}

// RecordGroupParticipantEvent appends a membership change to the journal and
// applies it to the participant snapshot. It reports whether the event was
// new: a redelivered event (same group, participant, action and time) is
// ignored. The snapshot only changes when the group is stored and the event
// is not older than the participant's snapshot row, so a later full refresh
// is never overwritten by an older notification.
func (d *DB) RecordGroupParticipantEvent(ev GroupParticipantEvent) (bool, error) {
	ev.GroupJID = strings.TrimSpace(ev.GroupJID)
	ev.ParticipantJID = strings.TrimSpace(ev.ParticipantJID)
	if !strings.HasSuffix(ev.GroupJID, "@g.us") || ev.ParticipantJID == "" {
		return false, fmt.Errorf("group and participant JIDs are required")
	}
	if !validGroupParticipantAction(ev.Action) {
		return false, fmt.Errorf("unknown group participant action %q", ev.Action)
	}
	if ev.Timestamp.IsZero() {
		return false, fmt.Errorf("group participant event timestamp is required")
	}
	ts := unix(ev.Timestamp.UTC())
	recorded := ev.RecordedAt
	if recorded.IsZero() {
		recorded = nowUTC()
	}

	tx, err := d.sql.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`INSERT INTO group_participant_events
		(group_jid, participant_jid, action, actor_jid, reason, ts, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (group_jid, participant_jid, action, ts) DO NOTHING`,
		ev.GroupJID, ev.ParticipantJID, ev.Action, strings.TrimSpace(ev.ActorJID), strings.TrimSpace(ev.Reason), ts, unix(recorded.UTC()))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, tx.Commit()
	}
	if err := applyGroupParticipantEvent(tx, ev.GroupJID, ev.ParticipantJID, ev.Action, ts); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func applyGroupParticipantEvent(tx *sql.Tx, group, participant, action string, ts int64) error {
	if action == GroupParticipantLeave {
		_, err := tx.Exec(`DELETE FROM group_participants
			WHERE group_jid = ? AND user_jid = ? AND updated_at <= ?`, group, participant, ts)
		return err
	}
	role := "member"
	if action == GroupParticipantPromote {
		role = "admin"
	}
	// A promotion never downgrades the group's creator, and only a stored
	// group gets snapshot rows (group_participants references groups).
	_, err := tx.Exec(`INSERT INTO group_participants (group_jid, user_jid, role, updated_at)
		SELECT ?1, ?2, ?3, ?4 WHERE EXISTS (SELECT 1 FROM groups WHERE jid = ?1)
		ON CONFLICT (group_jid, user_jid) DO UPDATE SET
			role = CASE
				WHEN ?5 = 'join' THEN group_participants.role
				WHEN ?5 = 'promote' AND group_participants.role = 'superadmin' THEN group_participants.role
				ELSE excluded.role
			END,
			updated_at = excluded.updated_at
		WHERE excluded.updated_at >= group_participants.updated_at`,
		group, participant, role, ts, action)
	return err
}

// ListGroupParticipantEvents returns a group's journal, newest first.
func (d *DB) ListGroupParticipantEvents(f GroupParticipantEventFilter) ([]GroupParticipantEvent, error) {
	group := strings.TrimSpace(f.GroupJID)
	if group == "" {
		return nil, fmt.Errorf("group JID is required")
	}
	exists, err := d.tableExists("group_participant_events")
	if err != nil || !exists {
		return []GroupParticipantEvent{}, err
	}
	query := `SELECT id, group_jid, participant_jid, action, actor_jid, reason, ts, recorded_at
		FROM group_participant_events WHERE group_jid = ?`
	args := []any{group}
	if !f.Since.IsZero() {
		query += ` AND ts >= ?`
		args = append(args, unix(f.Since.UTC()))
	}
	query += ` ORDER BY ts DESC, id DESC`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := d.sql.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []GroupParticipantEvent{}
	for rows.Next() {
		var ev GroupParticipantEvent
		var ts, recorded int64
		if err := rows.Scan(&ev.ID, &ev.GroupJID, &ev.ParticipantJID, &ev.Action, &ev.ActorJID, &ev.Reason, &ts, &recorded); err != nil {
			return nil, err
		}
		ev.Timestamp = fromUnix(ts)
		ev.RecordedAt = fromUnix(recorded)
		events = append(events, ev)
	}
	return events, rows.Err()
}

// migrateGroupParticipantEventIdentity rewrites a hidden-user identity to its
// phone-number JID in the journal. A row that would duplicate an existing
// phone-number row is dropped: it is the same event.
func migrateGroupParticipantEventIdentity(tx *sql.Tx, lid, pn string) error {
	if _, err := tx.Exec(`UPDATE OR IGNORE group_participant_events SET participant_jid = ? WHERE participant_jid = ?`, pn, lid); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_participant_events WHERE participant_jid = ?`, lid); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE group_participant_events SET actor_jid = ? WHERE actor_jid = ?`, pn, lid)
	return err
}
