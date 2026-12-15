package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
)

func newGroupsEventsCmd(flags *rootFlags) *cobra.Command {
	var group string
	var since string
	var limit int
	cmd := &cobra.Command{
		Use:   "events",
		Short: "List observed participant joins, leaves, and role changes (local)",
		Long: `List the participant changes that sync observed for a group: joins, leaves,
promotions to admin, and demotions, with who made the change and when.

This command reads the local database and does not connect to WhatsApp.
Only changes that arrived while sync was running, or in the offline backlog
replayed when it reconnected, are recorded; history sync does not backfill
older changes.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(group) == "" {
				return fmt.Errorf("--jid is required")
			}
			gjid, err := parseGroupJID(group)
			if err != nil {
				return err
			}
			if limit < 0 {
				return fmt.Errorf("--limit must be zero or positive")
			}
			filter := store.GroupParticipantEventFilter{GroupJID: gjid.String(), Limit: limit}
			if strings.TrimSpace(since) != "" {
				t, err := parseTime(since)
				if err != nil {
					return fmt.Errorf("--since: %w", err)
				}
				filter.Since = t
			}

			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()
			a, lk, err := newApp(ctx, flags, false, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			events, err := a.DB().ListGroupParticipantEvents(filter)
			if err != nil {
				return err
			}
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, events)
			}
			w := newTableWriter(os.Stdout)
			fmt.Fprintln(w, "TIME\tACTION\tPARTICIPANT\tBY\tREASON")
			for _, ev := range events {
				actor := ev.ActorJID
				if actor == "" {
					actor = "-"
				}
				reason := ev.Reason
				if reason == "" {
					reason = "-"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
					ev.Timestamp.Local().Format(time.DateTime), ev.Action, ev.ParticipantJID, actor, sanitize(reason))
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&group, "jid", "", "group JID (…@g.us)")
	cmd.Flags().StringVar(&since, "since", "", "only events at or after this time (RFC3339 or YYYY-MM-DD)")
	cmd.Flags().IntVar(&limit, "limit", 100, "maximum events to show, newest first (0 for all)")
	return cmd
}
