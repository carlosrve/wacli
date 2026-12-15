package app

import (
	"context"
	"strings"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/openclaw/wacli/internal/store"
)

// storeGroupParticipantEvents journals the joins, leaves, promotions and
// demotions in a group notification and applies them to the stored
// participant snapshot. Identities are stored in the same canonical form as
// the snapshot, so a hidden-user (@lid) participant matches its phone row.
// It returns how many events were new.
func (a *App) storeGroupParticipantEvents(ctx context.Context, v *events.GroupInfo) (int, error) {
	if v == nil || v.JID.Server != types.GroupServer || v.Timestamp.IsZero() {
		return 0, nil
	}
	actor := ""
	switch {
	case v.SenderPN != nil && !v.SenderPN.IsEmpty():
		actor = canonicalJIDString(*v.SenderPN)
	case v.Sender != nil && !v.Sender.IsEmpty():
		actor = a.canonicalStoreJID(ctx, *v.Sender).String()
	}
	group := v.JID.ToNonAD().String()
	stored := 0
	for _, change := range []struct {
		action string
		users  []types.JID
	}{
		{store.GroupParticipantJoin, v.Join},
		{store.GroupParticipantLeave, v.Leave},
		{store.GroupParticipantPromote, v.Promote},
		{store.GroupParticipantDemote, v.Demote},
	} {
		for _, user := range change.users {
			if user.IsEmpty() {
				continue
			}
			reason := ""
			if change.action == store.GroupParticipantJoin {
				reason = strings.TrimSpace(v.JoinReason)
			}
			isNew, err := a.db.RecordGroupParticipantEvent(store.GroupParticipantEvent{
				GroupJID:       group,
				ParticipantJID: a.canonicalStoreJID(ctx, user).String(),
				Action:         change.action,
				ActorJID:       actor,
				Reason:         reason,
				Timestamp:      v.Timestamp,
			})
			if err != nil {
				return stored, err
			}
			if isNew {
				stored++
			}
		}
	}
	return stored, nil
}
