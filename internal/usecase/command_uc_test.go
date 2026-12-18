package usecase

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"wa-notif/internal/adapter/storage"
	"wa-notif/internal/domain/entity"
)

const (
	serviceJID = "6280000000001@s.whatsapp.net" // nomor klien default (service)
	adminPhone = "6281111111111"
	adminJID   = adminPhone + "@s.whatsapp.net"
	simrsPhone = "6282222222222"
	simrsJID   = simrsPhone + "@s.whatsapp.net"
)

type cmdEnv struct {
	uc       *CommandUseCase
	clients  *storage.ClientRepo
	tokens   *storage.TokenRepo
	sessions fakeSessions
	service  *fakeGateway
	now      time.Time
}

func newCmdEnv(t *testing.T) *cmdEnv {
	t.Helper()
	_, clients, tokens := newBootstrap(t)
	ctx := context.Background()
	if err := clients.Create(ctx, &entity.Client{ID: entity.DefaultClientID, Name: "Default", JID: "6280000000001:3@s.whatsapp.net"}); err != nil {
		t.Fatal(err)
	}
	service := &fakeGateway{connected: true, own: serviceJID}
	sessions := fakeSessions{entity.DefaultClientID: service}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	uc := NewCommandUseCase(clients, tokens, sessions, CommandConfig{AdminPhones: []string{"0811-1111-1111"}}, log)
	env := &cmdEnv{uc: uc, clients: clients, tokens: tokens, sessions: sessions, service: service, now: time.Now()}
	uc.now = func() time.Time { return env.now }
	uc.connectWait = 2 * time.Second
	return env
}

func (e *cmdEnv) fromAdmin(text string) {
	e.uc.HandleCommand(entity.DefaultClientID, entity.IncomingMessage{
		Text: text, SenderPhone: adminPhone, ReplyTo: adminJID, Timestamp: e.now,
	})
}

func (e *cmdEnv) selfChat(clientID, own, text string) {
	e.uc.HandleCommand(clientID, entity.IncomingMessage{Text: text, SelfChat: true, ReplyTo: own, Timestamp: e.now})
}

func last(msgs []string) string {
	if len(msgs) == 0 {
		return ""
	}
	return msgs[len(msgs)-1]
}

// registerSimrs: alur lengkap #daftar → pairing → token terkirim.
func (e *cmdEnv) registerSimrs(t *testing.T) (clientID, token string) {
	t.Helper()
	e.fromAdmin("#daftar 082222222222 SIMRS RS X")

	code := last(e.service.sentTo(simrsJID))
	if !strings.Contains(code, "ABCD-EFGH") || !strings.Contains(code, "SIMRS RS X") {
		t.Fatalf("pairing code message to target = %q", code)
	}
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "dikirim ke "+simrsPhone) {
		t.Fatalf("admin reply = %q", r)
	}

	clientID = "simrs-rs-x"
	sess := e.sessions.get(clientID)
	if sess == nil || sess.pairingPhone != simrsPhone {
		t.Fatalf("pairing not started for %s: %+v", simrsPhone, sess)
	}

	// Pemilik memasukkan kode: pairing berhasil dan sesi tersambung.
	sess.setConnected(simrsJID)
	e.uc.HandlePaired(clientID, "6282222222222:9@s.whatsapp.net")

	self := sess.sentTo(simrsJID)
	if len(self) != 2 || !strings.Contains(self[0], "Authorization: Bearer") || !strings.HasPrefix(self[1], "wn_") {
		t.Fatalf("token messages to self = %q", self)
	}
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "berhasil ditautkan") {
		t.Fatalf("admin confirmation = %q", r)
	}
	return clientID, self[1]
}

func TestRegisterPairAndUseToken(t *testing.T) {
	e := newCmdEnv(t)
	clientID, token := e.registerSimrs(t)
	ctx := context.Background()

	c, err := e.clients.GetByID(ctx, clientID)
	if err != nil || c.Phone != simrsPhone || c.JID != "6282222222222:9@s.whatsapp.net" || c.Name != "SIMRS RS X" {
		t.Fatalf("client = %+v, %v", c, err)
	}
	got, err := NewAuthUseCase(e.clients, e.tokens).Authenticate(ctx, token)
	if err != nil || got.ID != clientID {
		t.Fatalf("token from pairing does not authenticate: %v, %v", got, err)
	}

	// #daftar lagi untuk nomor yang sudah tersambung: ditolak.
	e.fromAdmin("#daftar 082222222222 Lain")
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "sudah terdaftar") {
		t.Fatalf("re-register reply = %q", r)
	}
}

func TestRePairKeepsTokens(t *testing.T) {
	e := newCmdEnv(t)
	clientID, token := e.registerSimrs(t)

	// Sesi putus (logout dari HP), admin mendaftarkan ulang nomor yang sama.
	e.sessions.get(clientID).connected = false
	e.fromAdmin("#daftar 082222222222")
	if e.sessions.get(clientID).pairingPhone != simrsPhone {
		t.Fatal("re-register did not reuse the existing client")
	}
	sess := e.sessions.get(clientID)
	sess.setConnected(simrsJID)
	e.uc.HandlePaired(clientID, "6282222222222:10@s.whatsapp.net")

	if msg := last(sess.sentTo(simrsJID)); !strings.Contains(msg, "tersambung kembali") {
		t.Fatalf("re-pair message = %q", msg)
	}
	if _, err := NewAuthUseCase(e.clients, e.tokens).Authenticate(context.Background(), token); err != nil {
		t.Fatalf("old token must stay valid after re-pair: %v", err)
	}
}

func TestRotateAndRevoke(t *testing.T) {
	e := newCmdEnv(t)
	clientID, oldToken := e.registerSimrs(t)
	sess := e.sessions.get(clientID)
	auth := NewAuthUseCase(e.clients, e.tokens)
	ctx := context.Background()

	e.selfChat(clientID, simrsJID, "#token baru")
	msgs := sess.sentTo(simrsJID)
	info, newToken := msgs[len(msgs)-2], msgs[len(msgs)-1]
	if !strings.HasPrefix(newToken, "wn_") || newToken == oldToken {
		t.Fatalf("new token message = %q", newToken)
	}
	if !strings.Contains(info, "Token lama masih berlaku sampai") || !strings.Contains(info, "#cabut lama") {
		t.Fatalf("rotation info = %q", info)
	}

	// Masa transisi: token lama masih berlaku, lalu kedaluwarsa setelah 24 jam.
	if _, err := auth.Authenticate(ctx, oldToken); err != nil {
		t.Fatalf("old token rejected during grace: %v", err)
	}
	auth.now = func() time.Time { return e.now.Add(24*time.Hour + time.Second) }
	if _, err := auth.Authenticate(ctx, oldToken); err == nil {
		t.Fatal("old token still valid after grace period")
	}
	if _, err := auth.Authenticate(ctx, newToken); err != nil {
		t.Fatalf("new token rejected: %v", err)
	}
	auth.now = time.Now

	// Batas sekali per menit.
	e.selfChat(clientID, simrsJID, "#token baru")
	if r := last(sess.sentTo(simrsJID)); !strings.Contains(r, "Coba lagi") {
		t.Fatalf("rate limit reply = %q", r)
	}

	// #cabut lama: token lama langsung nonaktif, yang baru tetap.
	e.selfChat(clientID, simrsJID, "#cabut lama")
	if r := last(sess.sentTo(simrsJID)); !strings.Contains(r, "1 token lama dicabut") {
		t.Fatalf("revoke reply = %q", r)
	}
	if _, err := auth.Authenticate(ctx, oldToken); err == nil {
		t.Fatal("old token still valid after #cabut lama")
	}
	if _, err := auth.Authenticate(ctx, newToken); err != nil {
		t.Fatalf("newest token revoked: %v", err)
	}
	e.selfChat(clientID, simrsJID, "#cabut lama")
	if r := last(sess.sentTo(simrsJID)); !strings.Contains(r, "Tidak ada token lama") {
		t.Fatalf("second revoke reply = %q", r)
	}
}

func TestStatusAndHelp(t *testing.T) {
	e := newCmdEnv(t)
	clientID, _ := e.registerSimrs(t)
	sess := e.sessions.get(clientID)

	e.selfChat(clientID, simrsJID, "#STATUS")
	st := last(sess.sentTo(simrsJID))
	if !strings.Contains(st, "Sesi: CONNECTED") || !strings.Contains(st, "Token aktif: 1") || !strings.Contains(st, "tanpa batas waktu") {
		t.Fatalf("status = %q", st)
	}

	// Klien biasa: hanya perintah klien.
	e.selfChat(clientID, simrsJID, "#help")
	h := last(sess.sentTo(simrsJID))
	if !strings.Contains(h, "#token baru") || strings.Contains(h, "#daftar") {
		t.Fatalf("client help = %q", h)
	}
	// Nomor service di chat diri sendiri: perintah klien + admin.
	e.selfChat(entity.DefaultClientID, serviceJID, "#help")
	h = last(e.service.sentTo(serviceJID))
	if !strings.Contains(h, "#token baru") || !strings.Contains(h, "#daftar") {
		t.Fatalf("service self help = %q", h)
	}
	// Admin dari nomor lain: hanya perintah admin.
	e.fromAdmin("#help")
	h = last(e.service.sentTo(adminJID))
	if strings.Contains(h, "#token baru") || !strings.Contains(h, "#hapus") {
		t.Fatalf("admin help = %q", h)
	}
	// Admin tidak boleh pakai perintah klien milik nomor service.
	e.fromAdmin("#token baru")
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "Perintah tidak dikenal") {
		t.Fatalf("admin #token baru reply = %q", r)
	}
}

func TestIgnoredMessages(t *testing.T) {
	e := newCmdEnv(t)

	// Bukan admin: tidak dibalas.
	e.uc.HandleCommand(entity.DefaultClientID, entity.IncomingMessage{
		Text: "#help", SenderPhone: "6289999999999", ReplyTo: "6289999999999@s.whatsapp.net", Timestamp: e.now,
	})
	// Perintah lama (terkirim saat service mati): tidak dijalankan.
	e.uc.HandleCommand(entity.DefaultClientID, entity.IncomingMessage{
		Text: "#help", SenderPhone: adminPhone, ReplyTo: adminJID, Timestamp: e.now.Add(-10 * time.Minute),
	})
	if n := len(e.service.sent); n != 0 {
		t.Fatalf("want no replies, got %d: %q", n, e.service.sent[0].Body)
	}
}

func TestListAndDelete(t *testing.T) {
	e := newCmdEnv(t)
	clientID, token := e.registerSimrs(t)
	ctx := context.Background()

	e.fromAdmin("#klien")
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "simrs-rs-x — SIMRS RS X — "+simrsPhone+" — CONNECTED") || !strings.Contains(r, "(2)") {
		t.Fatalf("#klien = %q", r)
	}

	e.fromAdmin("#hapus default")
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "tidak bisa dihapus") {
		t.Fatalf("#hapus default = %q", r)
	}

	sess := e.sessions.get(clientID)
	e.fromAdmin("#hapus " + clientID)
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "dihapus") || !strings.Contains(r, "1 token dicabut") {
		t.Fatalf("#hapus = %q", r)
	}
	if !sess.loggedOut || e.sessions.get(clientID) != nil {
		t.Fatal("session not logged out and removed")
	}
	if _, err := NewAuthUseCase(e.clients, e.tokens).Authenticate(ctx, token); err == nil {
		t.Fatal("token of deleted client still valid")
	}
	if _, err := e.clients.GetByID(ctx, clientID); err == nil {
		t.Fatal("deleted client still returned")
	}

	// Nomor yang sama bisa didaftarkan lagi sebagai klien baru.
	e.fromAdmin("#daftar 082222222222 SIMRS RS X")
	if s := e.sessions.get("simrs-rs-x-2222"); s == nil || s.pairingPhone != simrsPhone {
		t.Fatalf("re-register after delete did not create a new client: %v", e.sessions.SessionIDs())
	}
}

func TestRegisterValidationAndExpiry(t *testing.T) {
	e := newCmdEnv(t)

	e.fromAdmin("#daftar")
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "Format: #daftar") {
		t.Fatalf("usage reply = %q", r)
	}
	e.fromAdmin("#daftar 123 X")
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "Nomor tidak valid") {
		t.Fatalf("invalid number reply = %q", r)
	}
	e.fromAdmin("#daftar 6280000000001 Service")
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "nomor service sendiri") {
		t.Fatalf("service number reply = %q", r)
	}

	e.fromAdmin("#daftar 082222222222 SIMRS")
	e.uc.HandlePairingExpired("simrs")
	if r := last(e.service.sentTo(adminJID)); !strings.Contains(r, "kedaluwarsa") || !strings.Contains(r, "#daftar "+simrsPhone) {
		t.Fatalf("expiry notice = %q", r)
	}
	// Kedaluwarsa kedua (tanpa permintaan tertunda) tidak mengirim apa-apa.
	n := len(e.service.sent)
	e.uc.HandlePairingExpired("simrs")
	if len(e.service.sent) != n {
		t.Fatal("expiry without pending request sent a message")
	}
}

func TestPairedWithoutTokenForDefault(t *testing.T) {
	// Instalasi baru: klien default belum punya token; setelah pairing QR,
	// token dikirim ke chat diri sendiri nomor service.
	e := newCmdEnv(t)
	e.uc.HandlePaired(entity.DefaultClientID, "6280000000001:3@s.whatsapp.net")
	self := e.service.sentTo(serviceJID)
	if len(self) != 2 || !strings.HasPrefix(self[1], "wn_") {
		t.Fatalf("default token messages = %q", self)
	}
}

func TestSendReminders(t *testing.T) {
	e := newCmdEnv(t)
	clientID, oldToken := e.registerSimrs(t)
	sess := e.sessions.get(clientID)
	ctx := context.Background()

	// Token lama dipakai, lalu rotasi.
	if _, err := NewAuthUseCase(e.clients, e.tokens).Authenticate(ctx, oldToken); err != nil {
		t.Fatal(err)
	}
	e.selfChat(clientID, simrsJID, "#token baru")
	before := len(sess.sentTo(simrsJID))

	// Belum masuk jendela 1 jam: tidak ada pengingat.
	e.uc.SendReminders(ctx)
	if len(sess.sentTo(simrsJID)) != before {
		t.Fatal("reminder sent too early")
	}

	// 30 menit sebelum kedaluwarsa: satu pengingat, tidak diulang.
	e.now = e.now.Add(23*time.Hour + 30*time.Minute)
	e.uc.SendReminders(ctx)
	e.uc.SendReminders(ctx)
	msgs := sess.sentTo(simrsJID)
	if len(msgs) != before+1 || !strings.Contains(msgs[len(msgs)-1], "masih dipakai") {
		t.Fatalf("reminders = %q", msgs[before:])
	}
}

func TestClientIDFor(t *testing.T) {
	e := newCmdEnv(t)
	ctx := context.Background()
	for name, want := range map[string]string{
		"SIMRS RS X":            "simrs-rs-x",
		"  Photo -- Annotated ": "photo-annotated",
		"🚀":                     "klien",
		"default":               "default-0000",
	} {
		got, err := e.uc.clientIDFor(ctx, name, "6280000000000")
		if err != nil || got != want {
			t.Errorf("clientIDFor(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestFormatTime(t *testing.T) {
	ts := time.Date(2026, 12, 19, 7, 5, 0, 0, time.UTC)
	if got := formatTime(ts); got != "19 Des 2026 14:05 WIB" {
		t.Fatalf("formatTime = %q", got)
	}
}
