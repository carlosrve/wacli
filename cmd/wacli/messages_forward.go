package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func newMessagesForwardCmd(flags *rootFlags) *cobra.Command {
	var chat string
	var id string
	var to string
	var pick int
	var caption string
	postSendWait := postSendRetryReceiptWait

	cmd := &cobra.Command{
		Use:   "forward",
		Short: "Forward a stored message",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(chat) == "" || strings.TrimSpace(id) == "" || strings.TrimSpace(to) == "" {
				return fmt.Errorf("--chat, --id, and --to are required")
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}
			var captionOverride *string
			if cmd.Flags().Changed("caption") {
				captionOverride = &caption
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
			source, _, err := loadMessageMutationTarget(ctx, a, chat, id)
			if err != nil {
				return err
			}
			if err := validateMessageCanForward(source); err != nil {
				return err
			}
			if err := validateForwardCaption(source, captionOverride); err != nil {
				return err
			}
			var mediaInfo *store.MediaDownloadInfo
			if strings.TrimSpace(source.MediaType) != "" {
				info, err := a.DB().GetMediaDownloadInfo(source.ChatJID, source.MsgID)
				if err != nil {
					return err
				}
				mediaInfo = &info
			}
			toJID, err := resolveRecipient(a, to, recipientOptions{pick: pick, asJSON: flags.asJSON})
			if err != nil {
				return err
			}
			if mediaInfo != nil && toJID.Server == types.NewsletterServer {
				return fmt.Errorf("media forwarding to channels is not supported")
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}
			toJID = warmupRecipient(ctx, a.WA(), toJID, os.Stderr)
			if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
				return err
			}
			payload, err := buildForwardedMessage(source, mediaInfo, captionOverride)
			if err != nil {
				return err
			}
			sentID, err := runSendOperation(ctx, reconnectForSend(a), func(ctx context.Context) (types.MessageID, error) {
				return a.WA().SendProtoMessage(ctx, toJID, payload.Message)
			})
			if err != nil {
				return err
			}

			now := time.Now().UTC()
			chatName := a.WA().ResolveChatName(ctx, toJID, "")
			var storeErr error
			if err := a.DB().UpsertChat(toJID.String(), chatKindFromJID(toJID), chatName, now); err != nil {
				storeErr = fmt.Errorf("chat update: %w", err)
			}
			if err := a.DB().UpsertMessage(store.UpsertMessageParams{
				ChatJID:         toJID.String(),
				ChatName:        chatName,
				MsgID:           string(sentID),
				SenderName:      "me",
				Timestamp:       now,
				FromMe:          true,
				Text:            payload.Text,
				DisplayText:     payload.Text,
				MediaType:       payload.MediaType,
				MediaCaption:    payload.MediaCaption,
				Filename:        payload.Filename,
				MimeType:        payload.MimeType,
				DirectPath:      payload.DirectPath,
				MediaKey:        payload.MediaKey,
				FileSHA256:      payload.FileSHA256,
				FileEncSHA256:   payload.FileEncSHA256,
				FileLength:      payload.FileLength,
				IsForwarded:     true,
				ForwardingScore: payload.ForwardingScore,
			}); err != nil {
				storeErr = errors.Join(storeErr, fmt.Errorf("message update: %w", err))
			}
			warnSendStoreFailure(os.Stderr, string(sentID), storeErr)

			waitForPostSendRetryReceipts(ctx, postSendWait)

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, addStoreWarning(map[string]any{
					"forwarded": true,
					"to":        toJID.String(),
					"id":        sentID,
					"source":    source.MsgID,
				}, storeErr))
			}
			fmt.Fprintf(os.Stdout, "Forwarded message %s to %s (id %s)\n", source.MsgID, toJID.String(), sentID)
			return nil
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "source chat JID or phone number")
	cmd.Flags().StringVar(&id, "id", "", "source message ID to forward")
	cmd.Flags().StringVar(&to, "to", "", "recipient JID, phone number, or contact/group/chat name")
	cmd.Flags().IntVar(&pick, "pick", 0, "when --to is ambiguous, pick the Nth match (1-indexed)")
	cmd.Flags().StringVar(&caption, "caption", "", "replace the caption of a forwarded image, video, GIF, or document; an empty value removes it")
	cmd.Flags().DurationVar(&postSendWait, "post-send-wait", postSendRetryReceiptWait, "keep the connection alive after forward so retry receipts can be handled (0 disables)")
	return cmd
}

func validateMessageCanForward(msg store.Message) error {
	if msg.Revoked {
		return fmt.Errorf("message %s is deleted", msg.MsgID)
	}
	if msg.DeletedForMe {
		return fmt.Errorf("message %s was deleted for me", msg.MsgID)
	}
	if strings.TrimSpace(msg.ReactionToID) != "" {
		return fmt.Errorf("reaction messages cannot be forwarded")
	}
	mediaType := strings.ToLower(strings.TrimSpace(msg.MediaType))
	if mediaType != "" && !isStoredMediaType(mediaType) {
		return fmt.Errorf("%s messages cannot be forwarded", mediaType)
	}
	if mediaType == "" && strings.TrimSpace(messageForwardText(msg)) == "" {
		return fmt.Errorf("only text messages can be forwarded")
	}
	return nil
}

// validateForwardCaption accepts --caption only for media that carries a
// caption on WhatsApp, so the replacement is never silently dropped.
func validateForwardCaption(msg store.Message, caption *string) error {
	if caption == nil {
		return nil
	}
	mediaType := strings.ToLower(strings.TrimSpace(msg.MediaType))
	switch mediaType {
	case "image", "video", "gif", "document":
		return nil
	case "":
		return fmt.Errorf("--caption only applies to media forwards; message %s is text", msg.MsgID)
	default:
		return fmt.Errorf("--caption does not apply to %s messages; WhatsApp %s messages have no caption", mediaType, mediaType)
	}
}

func messageForwardText(msg store.Message) string {
	if strings.TrimSpace(msg.Text) != "" {
		return msg.Text
	}
	if strings.TrimSpace(msg.DisplayText) != "" {
		return msg.DisplayText
	}
	return ""
}

type forwardedMessagePayload struct {
	Message         *waProto.Message
	Text            string
	MediaType       string
	MediaCaption    string
	Filename        string
	MimeType        string
	DirectPath      string
	MediaKey        []byte
	FileSHA256      []byte
	FileEncSHA256   []byte
	FileLength      uint64
	ForwardingScore uint32
}

// buildForwardedMessage rebuilds a stored message as a forward. A non-nil
// caption replaces the stored media caption; an empty one removes it, as
// WhatsApp clients allow when forwarding media.
func buildForwardedMessage(msg store.Message, mediaInfo *store.MediaDownloadInfo, caption *string) (forwardedMessagePayload, error) {
	if err := validateForwardCaption(msg, caption); err != nil {
		return forwardedMessagePayload{}, err
	}
	forwardingScore := msg.ForwardingScore + 1
	mediaType := strings.ToLower(strings.TrimSpace(msg.MediaType))
	if mediaType == "" {
		text := messageForwardText(msg)
		return forwardedMessagePayload{
			Message:         buildForwardedTextMessage(text, forwardingScore),
			Text:            text,
			ForwardingScore: forwardingScore,
		}, nil
	}
	if mediaInfo == nil {
		return forwardedMessagePayload{}, fmt.Errorf("message has no media metadata")
	}
	if err := validateStoredMediaInfo(*mediaInfo); err != nil {
		return forwardedMessagePayload{}, err
	}

	mediaCaption := msg.MediaCaption
	if caption != nil {
		mediaCaption = *caption
	}
	payload := forwardedMessagePayload{
		Text:            mediaCaption,
		MediaType:       mediaType,
		MediaCaption:    mediaCaption,
		Filename:        mediaInfo.Filename,
		MimeType:        mediaInfo.MimeType,
		DirectPath:      mediaInfo.DirectPath,
		MediaKey:        append([]byte(nil), mediaInfo.MediaKey...),
		FileSHA256:      append([]byte(nil), mediaInfo.FileSHA256...),
		FileEncSHA256:   append([]byte(nil), mediaInfo.FileEncSHA256...),
		FileLength:      mediaInfo.FileLength,
		ForwardingScore: forwardingScore,
	}
	ctx := forwardedContextInfo(forwardingScore)
	message, err := buildStoredMediaMessage(mediaType, mediaCaption, *mediaInfo, ctx)
	if err != nil {
		return forwardedMessagePayload{}, err
	}
	payload.Message = message
	if mediaType == "document" && strings.TrimSpace(payload.Filename) == "" {
		payload.Filename = "document"
	}
	return payload, nil
}

func buildForwardedTextMessage(text string, forwardingScore uint32) *waProto.Message {
	return &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{
			Text:        proto.String(text),
			ContextInfo: forwardedContextInfo(forwardingScore),
		},
	}
}

func forwardedContextInfo(forwardingScore uint32) *waProto.ContextInfo {
	if forwardingScore == 0 {
		forwardingScore = 1
	}
	return &waProto.ContextInfo{
		IsForwarded:     proto.Bool(true),
		ForwardingScore: proto.Uint32(forwardingScore),
	}
}
