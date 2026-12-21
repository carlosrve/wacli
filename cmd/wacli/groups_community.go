package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow/types"
)

func newGroupsCommunityCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "community",
		Short: "Manage the groups of a community",
	}
	cmd.AddCommand(newGroupsCommunityGroupsCmd(flags))
	cmd.AddCommand(newGroupsCommunityLinkCmd(flags, "link", "Move an existing group into a community"))
	cmd.AddCommand(newGroupsCommunityLinkCmd(flags, "unlink", "Take a group out of a community (the group stays)"))
	return cmd
}

type communityGroupEntry struct {
	JID          string `json:"jid"`
	Name         string `json:"name"`
	DefaultGroup bool   `json:"default_group"`
	HiddenGroup  bool   `json:"hidden_group"`
}

func communityGroupEntries(targets []*types.GroupLinkTarget) []communityGroupEntry {
	entries := make([]communityGroupEntry, 0, len(targets))
	for _, t := range targets {
		if t == nil {
			continue
		}
		entries = append(entries, communityGroupEntry{JID: t.JID.String(), Name: t.Name, DefaultGroup: t.IsDefaultSubGroup, HiddenGroup: t.IsHiddenSubGroup})
	}
	return entries
}

func newGroupsCommunityGroupsCmd(flags *rootFlags) *cobra.Command {
	var communityStr string
	cmd := &cobra.Command{
		Use:   "groups",
		Short: "List a community's groups (live)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(communityStr) == "" {
				return fmt.Errorf("--community is required")
			}
			community, err := parseGroupJID(communityStr)
			if err != nil {
				return err
			}
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, true, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}
			targets, err := a.WA().GetSubGroups(ctx, community)
			if err != nil {
				return err
			}
			entries := communityGroupEntries(targets)
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, entries)
			}
			for _, e := range entries {
				fmt.Fprintf(os.Stdout, "%s\t%s\n", e.JID, sanitize(e.Name))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&communityStr, "community", "", "community JID (…@g.us)")
	return cmd
}

func newGroupsCommunityLinkCmd(flags *rootFlags, action, short string) *cobra.Command {
	var communityStr string
	var jidStr string
	var hidden bool
	cmd := &cobra.Command{
		Use:   action,
		Short: short,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(communityStr) == "" || strings.TrimSpace(jidStr) == "" {
				return fmt.Errorf("--community and --jid are required")
			}
			community, err := parseGroupJID(communityStr)
			if err != nil {
				return err
			}
			gjid, err := parseGroupJID(jidStr)
			if err != nil {
				return err
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, true, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}
			if action == "link" {
				err = a.WA().LinkGroup(ctx, community, gjid, hidden)
			} else {
				err = a.WA().UnlinkGroup(ctx, community, gjid)
			}
			if err != nil {
				return err
			}
			if info, err := a.WA().GetGroupInfo(ctx, gjid); err == nil && info != nil {
				_ = persistGroupInfo(ctx, a.DB(), a.WA(), info)
			}
			if flags.asJSON {
				body := map[string]any{"community": community.String(), "jid": gjid.String(), "linked": action == "link"}
				if hidden {
					body["hidden"] = true
				}
				return out.WriteJSON(os.Stdout, body)
			}
			// Human confirmation goes to stderr; stdout is for structured data.
			fmt.Fprintln(os.Stderr, "OK")
			return nil
		},
	}
	cmd.Flags().StringVar(&communityStr, "community", "", "community JID (…@g.us)")
	cmd.Flags().StringVar(&jidStr, "jid", "", "group JID (…@g.us)")
	if action == "link" {
		cmd.Flags().BoolVar(&hidden, "hidden", false, "link the group hidden from community members who aren't in it (can't be changed later)")
	}
	return cmd
}
