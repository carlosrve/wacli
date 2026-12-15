package main

import (
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/store"
	waProto "go.mau.fi/whatsmeow/binary/proto"
)

func forwardCaptionTestMedia(mediaType string) store.MediaDownloadInfo {
	return store.MediaDownloadInfo{
		MediaType:     mediaType,
		Filename:      "report.pdf",
		MimeType:      "image/jpeg",
		DirectPath:    "/v/t62/synthetic",
		MediaKey:      []byte{1, 2, 3},
		FileSHA256:    []byte{4, 5, 6},
		FileEncSHA256: []byte{7, 8, 9},
		FileLength:    1234,
	}
}

func forwardedCaption(t *testing.T, msg *waProto.Message) string {
	t.Helper()
	switch {
	case msg.GetImageMessage() != nil:
		return msg.GetImageMessage().GetCaption()
	case msg.GetVideoMessage() != nil:
		return msg.GetVideoMessage().GetCaption()
	case msg.GetDocumentMessage() != nil:
		return msg.GetDocumentMessage().GetCaption()
	}
	t.Fatalf("message has no captioned media: %v", msg)
	return ""
}

func forwardedContext(msg *waProto.Message) *waProto.ContextInfo {
	switch {
	case msg.GetImageMessage() != nil:
		return msg.GetImageMessage().GetContextInfo()
	case msg.GetVideoMessage() != nil:
		return msg.GetVideoMessage().GetContextInfo()
	case msg.GetDocumentMessage() != nil:
		return msg.GetDocumentMessage().GetContextInfo()
	}
	return nil
}

func TestBuildForwardedMediaMessageReplacesCaption(t *testing.T) {
	replacement := "  new caption\n"
	empty := ""
	tests := []struct {
		name      string
		mediaType string
		caption   *string
		want      string
	}{
		{name: "image keeps stored caption", mediaType: "image", caption: nil, want: "original caption"},
		{name: "image replaced", mediaType: "image", caption: &replacement, want: replacement},
		{name: "image cleared", mediaType: "image", caption: &empty, want: ""},
		{name: "video replaced", mediaType: "video", caption: &replacement, want: replacement},
		{name: "gif cleared", mediaType: "gif", caption: &empty, want: ""},
		{name: "document replaced", mediaType: "document", caption: &replacement, want: replacement},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			media := forwardCaptionTestMedia(tc.mediaType)
			payload, err := buildForwardedMessage(store.Message{
				MsgID:           "mid",
				MediaType:       tc.mediaType,
				MediaCaption:    "original caption",
				ForwardingScore: 1,
			}, &media, tc.caption)
			if err != nil {
				t.Fatalf("buildForwardedMessage: %v", err)
			}
			if got := forwardedCaption(t, payload.Message); got != tc.want {
				t.Fatalf("wire caption = %q, want %q", got, tc.want)
			}
			// The local copy records what was actually sent.
			if payload.MediaCaption != tc.want || payload.Text != tc.want {
				t.Fatalf("stored caption = %q / text = %q, want %q", payload.MediaCaption, payload.Text, tc.want)
			}
			ctx := forwardedContext(payload.Message)
			if !ctx.GetIsForwarded() || ctx.GetForwardingScore() != 2 {
				t.Fatalf("a captioned forward must stay a forward: forwarded=%v score=%d", ctx.GetIsForwarded(), ctx.GetForwardingScore())
			}
			if string(payload.MediaKey) != string(media.MediaKey) || payload.DirectPath != media.DirectPath {
				t.Fatalf("media reference changed: %+v", payload)
			}
		})
	}
}

func TestForwardCaptionRejectsMessagesWithoutCaptions(t *testing.T) {
	caption := "new caption"
	empty := ""
	for _, tc := range []struct {
		name string
		msg  store.Message
	}{
		{name: "text", msg: store.Message{MsgID: "mid", Text: "hello"}},
		{name: "audio", msg: store.Message{MsgID: "mid", MediaType: "audio"}},
		{name: "sticker", msg: store.Message{MsgID: "mid", MediaType: "sticker"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, value := range []*string{&caption, &empty} {
				if err := validateForwardCaption(tc.msg, value); err == nil || !strings.Contains(err.Error(), "--caption") {
					t.Fatalf("validateForwardCaption(%q) = %v, want a --caption error", *value, err)
				}
				media := forwardCaptionTestMedia(tc.msg.MediaType)
				if _, err := buildForwardedMessage(tc.msg, &media, value); err == nil {
					t.Fatal("buildForwardedMessage accepted a caption that WhatsApp would drop")
				}
			}
			if err := validateForwardCaption(tc.msg, nil); err != nil {
				t.Fatalf("no --caption must stay valid: %v", err)
			}
		})
	}
}

func TestMessagesForwardCaptionFlagDistinguishesEmptyFromUnset(t *testing.T) {
	cmd := newMessagesForwardCmd(&rootFlags{})
	if err := cmd.ParseFlags([]string{"--chat", "c", "--id", "i", "--to", "t"}); err != nil {
		t.Fatal(err)
	}
	if cmd.Flags().Changed("caption") {
		t.Fatal("an omitted --caption must keep the stored caption")
	}
	cmd = newMessagesForwardCmd(&rootFlags{})
	if err := cmd.ParseFlags([]string{"--caption", ""}); err != nil {
		t.Fatal(err)
	}
	if !cmd.Flags().Changed("caption") {
		t.Fatal(`--caption "" must remove the caption, not be ignored`)
	}
}
