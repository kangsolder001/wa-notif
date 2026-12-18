package whatsapp

import (
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestToCommand(t *testing.T) {
	m := newTestManager(t)
	device := m.container.NewDevice()
	own := types.NewADJID("6280000000001", 0, 3)
	device.ID = &own
	device.LID = types.NewJID("111111", types.HiddenUserServer)
	a := newWhatsmeowAdapter(device, 0, m.log, adapterHooks{})

	pn := func(u string) types.JID { return types.NewJID(u, types.DefaultUserServer) }
	lid := func(u string) types.JID { return types.NewJID(u, types.HiddenUserServer) }
	text := func(s string) *waProto.Message { return &waProto.Message{Conversation: proto.String(s)} }
	ext := func(s string) *waProto.Message {
		return &waProto.Message{ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(s)}}
	}
	ts := time.Now()

	tests := []struct {
		name        string
		src         types.MessageSource
		msg         *waProto.Message
		ok          bool
		selfChat    bool
		senderPhone string
		replyTo     string
	}{
		{"self chat by phone JID", types.MessageSource{Chat: pn("6280000000001"), Sender: own, IsFromMe: true},
			text(" #help "), true, true, "", "6280000000001@s.whatsapp.net"},
		{"self chat by own LID", types.MessageSource{Chat: lid("111111"), Sender: own, IsFromMe: true},
			ext("#status"), true, true, "", "6280000000001@s.whatsapp.net"},
		{"own message to someone else", types.MessageSource{Chat: pn("6289999999999"), Sender: own, IsFromMe: true},
			text("#help"), false, false, "", ""},
		{"other sender by phone", types.MessageSource{Chat: pn("6281111111111"), Sender: pn("6281111111111")},
			text("#klien"), true, false, "6281111111111", "6281111111111@s.whatsapp.net"},
		{"other sender by LID with SenderAlt", types.MessageSource{Chat: lid("222"), Sender: lid("222"), SenderAlt: pn("6281111111111")},
			text("#klien"), true, false, "6281111111111", "6281111111111@s.whatsapp.net"},
		{"other sender by unknown LID", types.MessageSource{Chat: lid("333"), Sender: lid("333")},
			text("#klien"), false, false, "", ""},
		{"group", types.MessageSource{Chat: types.NewJID("123", types.GroupServer), Sender: pn("6281111111111"), IsGroup: true},
			text("#klien"), false, false, "", ""},
		{"status broadcast", types.MessageSource{Chat: types.StatusBroadcastJID, Sender: pn("6281111111111")},
			text("#klien"), false, false, "", ""},
		{"not a command", types.MessageSource{Chat: pn("6281111111111"), Sender: pn("6281111111111")},
			text("halo #help"), false, false, "", ""},
		{"no text", types.MessageSource{Chat: pn("6281111111111"), Sender: pn("6281111111111")},
			&waProto.Message{}, false, false, "", ""},
	}
	for _, tt := range tests {
		got, ok := a.toCommand(&events.Message{Info: types.MessageInfo{MessageSource: tt.src, Timestamp: ts}, Message: tt.msg})
		if ok != tt.ok {
			t.Errorf("%s: ok=%v, want %v", tt.name, ok, tt.ok)
			continue
		}
		if !ok {
			continue
		}
		if got.SelfChat != tt.selfChat || got.SenderPhone != tt.senderPhone || got.ReplyTo != tt.replyTo || got.Text[0] != '#' {
			t.Errorf("%s: got %+v", tt.name, got)
		}
	}

	// Sesi yang belum pairing tidak memproses perintah.
	unpaired := newWhatsmeowAdapter(m.container.NewDevice(), 0, m.log, adapterHooks{})
	if _, ok := unpaired.toCommand(&events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: pn("6281111111111"), Sender: pn("6281111111111")}},
		Message: text("#help"),
	}); ok {
		t.Error("unpaired session accepted a command")
	}
}
