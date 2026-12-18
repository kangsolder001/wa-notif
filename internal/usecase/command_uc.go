package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
	"wa-notif/pkg/apitoken"
	"wa-notif/pkg/phone"
)

const (
	// commandMaxAge: perintah yang lebih tua dari ini (mis. terkirim saat
	// service mati) diabaikan, supaya tidak dijalankan belakangan.
	commandMaxAge = 5 * time.Minute
	// rotateMinInterval: jarak minimum antar #token baru per klien.
	rotateMinInterval = time.Minute
	// reminderWindow / reminderUsedWithin: pengingat dikirim bila token lama
	// kedaluwarsa dalam 1 jam dan masih dipakai dalam 24 jam terakhir.
	reminderWindow     = time.Hour
	reminderUsedWithin = 24 * time.Hour
)

type CommandConfig struct {
	// AdminPhones: nomor (format bebas, dinormalisasi) yang boleh mengirim
	// perintah admin ke nomor service. Nomor service sendiri selalu admin
	// lewat chat ke diri sendiri.
	AdminPhones []string
	// TokenGrace: masa berlaku token lama setelah #token baru.
	TokenGrace time.Duration
}

// CommandUseCase menangani perintah WhatsApp (#…), pendaftaran klien dengan
// kode pairing, pengiriman token setelah pairing, dan pengingat kedaluwarsa.
type CommandUseCase struct {
	clients  repository.ClientRepository
	tokens   repository.TokenRepository
	sessions repository.SessionRegistry
	admins   map[string]bool
	grace    time.Duration
	log      *slog.Logger

	now         func() time.Time
	connectWait time.Duration // tunggu sesi tersambung setelah pairing

	mu         sync.Mutex
	pending    map[string]pendingPairing // clientID → permintaan #daftar
	lastRotate map[string]time.Time
}

type pendingPairing struct {
	adminReplyTo string
	phone        string
}

func NewCommandUseCase(clients repository.ClientRepository, tokens repository.TokenRepository,
	sessions repository.SessionRegistry, cfg CommandConfig, log *slog.Logger) *CommandUseCase {
	admins := map[string]bool{}
	for _, p := range cfg.AdminPhones {
		if n, err := phone.Normalize(p); err == nil && !strings.Contains(n, "@") {
			admins[n] = true
		} else {
			log.Warn("Ignoring invalid admin number in config", "number", p)
		}
	}
	if cfg.TokenGrace <= 0 {
		cfg.TokenGrace = 24 * time.Hour
	}
	return &CommandUseCase{
		clients:     clients,
		tokens:      tokens,
		sessions:    sessions,
		admins:      admins,
		grace:       cfg.TokenGrace,
		log:         log,
		now:         time.Now,
		connectWait: 2 * time.Minute,
		pending:     map[string]pendingPairing{},
		lastRotate:  map[string]time.Time{},
	}
}

// HandleCommand memproses pesan perintah yang diterima sesi klien clientID.
func (uc *CommandUseCase) HandleCommand(clientID string, msg entity.IncomingMessage) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	if age := uc.now().Sub(msg.Timestamp); age > commandMaxAge {
		uc.log.Info("Ignoring stale WhatsApp command", "client", clientID, "age", age.Round(time.Second))
		return
	}

	owner := msg.SelfChat
	admin := clientID == entity.DefaultClientID && (msg.SelfChat || uc.admins[msg.SenderPhone])
	if !owner && !admin {
		return // pesan orang lain ke nomor klien/service: bukan untuk kita
	}

	fields := strings.Fields(msg.Text)
	cmd := strings.ToLower(fields[0])
	arg := ""
	if len(fields) > 1 {
		arg = strings.ToLower(fields[1])
	}
	uc.log.Info("WhatsApp command", "client", clientID, "command", cmd, "self_chat", msg.SelfChat)

	reply := func(text string) { uc.send(ctx, clientID, msg.ReplyTo, text) }

	switch {
	case cmd == "#help":
		reply(helpText(owner, admin))
	case owner && cmd == "#status":
		reply(uc.statusText(ctx, clientID))
	case owner && cmd == "#token" && arg == "baru":
		uc.rotateToken(ctx, clientID, msg.ReplyTo)
	case owner && cmd == "#cabut" && arg == "lama":
		reply(uc.revokeOld(ctx, clientID))
	case admin && cmd == "#daftar":
		uc.register(ctx, fields[1:], msg.ReplyTo)
	case admin && cmd == "#klien":
		reply(uc.listClients(ctx))
	case admin && cmd == "#hapus":
		reply(uc.deleteClient(ctx, fields[1:]))
	default:
		reply(fmt.Sprintf("Perintah tidak dikenal: %s\nKetik #help untuk daftar perintah.", strings.Join(fields[:min(len(fields), 2)], " ")))
	}
}

// send mengirim teks lewat sesi clientID ke JID to.
func (uc *CommandUseCase) send(ctx context.Context, clientID, to, text string) bool {
	gw, ok := uc.sessions.Session(clientID)
	if !ok || !gw.IsConnected() {
		uc.log.Warn("Cannot send WhatsApp reply: session not connected", "client", clientID)
		return false
	}
	m, err := entity.NewTextMessage(to, text)
	if err != nil {
		uc.log.Error("Invalid WhatsApp reply", "client", clientID, "error", err)
		return false
	}
	if _, err := gw.SendMessage(ctx, m); err != nil {
		uc.log.Error("Failed to send WhatsApp reply", "client", clientID, "error", err)
		return false
	}
	return true
}

// sendToSelf mengirim teks ke chat diri sendiri milik sesi clientID.
func (uc *CommandUseCase) sendToSelf(ctx context.Context, clientID, text string) bool {
	gw, ok := uc.sessions.Session(clientID)
	if !ok || gw.OwnJID() == "" {
		return false
	}
	return uc.send(ctx, clientID, gw.OwnJID(), text)
}

func helpText(owner, admin bool) string {
	var b strings.Builder
	b.WriteString("*Perintah wa-notif*\n")
	if owner {
		b.WriteString("\n_Kirim di chat ke diri sendiri:_\n")
		b.WriteString("#status — status sesi dan token API\n")
		b.WriteString("#token baru — buat token baru; token lama tetap berlaku 24 jam\n")
		b.WriteString("#cabut lama — nonaktifkan token lama sekarang juga\n")
	}
	if admin {
		b.WriteString("\n_Admin:_\n")
		b.WriteString("#daftar <nomor> <nama> — daftarkan klien; kode pairing dikirim ke nomornya\n")
		b.WriteString("#klien — daftar klien dan status sesinya\n")
		b.WriteString("#hapus <id> — hapus klien dan cabut semua tokennya\n")
	}
	b.WriteString("#help — daftar perintah ini")
	return b.String()
}

// ---- perintah klien ----

func (uc *CommandUseCase) statusText(ctx context.Context, clientID string) string {
	client, err := uc.clients.GetByID(ctx, clientID)
	if err != nil {
		return "❌ Data klien tidak ditemukan."
	}
	status := string(entity.StatusDisconnected)
	if gw, ok := uc.sessions.Session(clientID); ok {
		status = string(gw.GetSessionStatus())
	}
	now := uc.now()
	active, err := uc.tokens.ListActiveByClient(ctx, clientID, now)
	if err != nil {
		return "❌ Gagal membaca token."
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📊 *Status %s* (%s)\nSesi: %s\nToken aktif: %d", client.Name, client.ID, status, len(active))
	for _, t := range active {
		expiry := "tanpa batas waktu"
		if t.ExpiresAt != nil {
			expiry = "berlaku sampai " + formatTime(*t.ExpiresAt)
		}
		used := "belum pernah dipakai"
		if t.LastUsedAt != nil {
			used = "terakhir dipakai " + formatTime(*t.LastUsedAt)
		}
		fmt.Fprintf(&b, "\n• %s… dibuat %s; %s; %s", t.Prefix, formatTime(t.CreatedAt), expiry, used)
	}
	return b.String()
}

func (uc *CommandUseCase) rotateToken(ctx context.Context, clientID, replyTo string) {
	reply := func(text string) bool { return uc.send(ctx, clientID, replyTo, text) }
	now := uc.now()

	uc.mu.Lock()
	if last, ok := uc.lastRotate[clientID]; ok && now.Sub(last) < rotateMinInterval {
		uc.mu.Unlock()
		reply("⏳ Token baru baru saja dibuat. Coba lagi sebentar lagi.")
		return
	}
	uc.lastRotate[clientID] = now
	uc.mu.Unlock()

	client, err := uc.clients.GetByID(ctx, clientID)
	if err != nil {
		reply("❌ Data klien tidak ditemukan.")
		return
	}
	plain, tok, err := uc.issueToken(ctx, clientID)
	if err != nil {
		uc.log.Error("Failed to create token", "client", clientID, "error", err)
		reply("❌ Gagal membuat token baru.")
		return
	}
	if err := uc.tokens.ExpireOthers(ctx, clientID, tok.ID, now.Add(uc.grace)); err != nil {
		uc.log.Error("Failed to set grace period on old tokens", "client", clientID, "error", err)
	}

	others, _ := uc.tokens.ListActiveByClient(ctx, clientID, now)
	var b strings.Builder
	fmt.Fprintf(&b, "🔑 Token baru dibuat untuk *%s*. Token ada di pesan berikutnya; pakai sebagai header:\nAuthorization: Bearer <token>", client.Name)
	n := 0
	for _, t := range others {
		if t.ID == tok.ID || t.ExpiresAt == nil {
			continue
		}
		if n == 0 {
			b.WriteString("\n\nToken lama masih berlaku sampai:")
		}
		fmt.Fprintf(&b, "\n• %s… %s", t.Prefix, formatTime(*t.ExpiresAt))
		n++
	}
	if n > 0 {
		b.WriteString("\nPerbarui konfigurasi aplikasi sebelum itu, atau kirim #cabut lama untuk menonaktifkannya sekarang.")
	}
	b.WriteString("\n\nToken tidak ditampilkan lagi; simpan baik-baik.")

	if reply(b.String()) {
		reply(plain)
	}
}

// issueToken membuat token baru untuk klien dan mengembalikan teks aslinya.
func (uc *CommandUseCase) issueToken(ctx context.Context, clientID string) (string, *entity.APIToken, error) {
	plain, hash, prefix, err := apitoken.Generate()
	if err != nil {
		return "", nil, err
	}
	tok := &entity.APIToken{ClientID: clientID, Hash: hash, Prefix: prefix, CreatedAt: uc.now()}
	if err := uc.tokens.Create(ctx, tok); err != nil {
		return "", nil, err
	}
	return plain, tok, nil
}

func (uc *CommandUseCase) revokeOld(ctx context.Context, clientID string) string {
	now := uc.now()
	active, err := uc.tokens.ListActiveByClient(ctx, clientID, now)
	if err != nil {
		return "❌ Gagal membaca token."
	}
	if len(active) <= 1 {
		return "Tidak ada token lama yang aktif."
	}
	newest := active[len(active)-1]
	if err := uc.tokens.RevokeOthers(ctx, clientID, newest.ID, now); err != nil {
		uc.log.Error("Failed to revoke old tokens", "client", clientID, "error", err)
		return "❌ Gagal mencabut token lama."
	}
	return fmt.Sprintf("🗑️ %d token lama dicabut dan langsung nonaktif. Token yang masih aktif: %s…", len(active)-1, newest.Prefix)
}

// ---- perintah admin ----

var slugInvalid = regexp.MustCompile(`[^a-z0-9]+`)

// clientIDFor: id unik dari nama klien (mis. "SIMRS RS X" → "simrs-rs-x").
func (uc *CommandUseCase) clientIDFor(ctx context.Context, name, phoneNum string) (string, error) {
	base := strings.Trim(slugInvalid.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(base) > 24 {
		base = strings.TrimRight(base[:24], "-")
	}
	if base == "" {
		base = "klien"
	}
	candidates := []string{base, base + "-" + phoneNum[max(0, len(phoneNum)-4):]}
	for i := 2; i < 100; i++ {
		candidates = append(candidates, fmt.Sprintf("%s-%d", base, i))
	}
	for _, id := range candidates {
		if id == entity.DefaultClientID {
			continue
		}
		taken, err := uc.clients.IDTaken(ctx, id)
		if err != nil {
			return "", err
		}
		if !taken {
			return id, nil
		}
	}
	return "", errors.New("no free client id")
}

func (uc *CommandUseCase) findClientByPhone(ctx context.Context, phoneNum string) (*entity.Client, error) {
	list, err := uc.clients.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if c.PhoneNumber() == phoneNum {
			return c, nil
		}
	}
	return nil, nil
}

func (uc *CommandUseCase) register(ctx context.Context, args []string, adminReplyTo string) {
	reply := func(text string) { uc.send(ctx, entity.DefaultClientID, adminReplyTo, text) }

	if len(args) < 1 {
		reply("Format: #daftar <nomor> <nama>\nContoh: #daftar 081234567890 SIMRS RS X")
		return
	}
	phoneNum, err := phone.Normalize(args[0])
	if err != nil || strings.Contains(phoneNum, "@") {
		reply("❌ Nomor tidak valid: " + args[0])
		return
	}
	name := strings.TrimSpace(strings.Join(args[1:], " "))
	if name == "" {
		name = phoneNum
	}

	client, err := uc.findClientByPhone(ctx, phoneNum)
	if err != nil {
		reply("❌ Gagal membaca data klien.")
		return
	}
	created := false
	switch {
	case client != nil && client.ID == entity.DefaultClientID:
		reply("❌ Itu nomor service sendiri (klien default).")
		return
	case client != nil:
		if gw, ok := uc.sessions.Session(client.ID); ok && gw.IsConnected() {
			reply(fmt.Sprintf("Nomor %s sudah terdaftar sebagai *%s* (%s) dan tersambung.", phoneNum, client.Name, client.ID))
			return
		}
	default:
		id, err := uc.clientIDFor(ctx, name, phoneNum)
		if err != nil {
			reply("❌ Gagal membuat id klien.")
			return
		}
		client = &entity.Client{ID: id, Name: name, Phone: phoneNum, CreatedAt: uc.now()}
		if err := uc.clients.Create(ctx, client); err != nil {
			uc.log.Error("Failed to create client", "error", err)
			reply("❌ Gagal menyimpan klien baru.")
			return
		}
		created = true
	}

	code, err := uc.sessions.StartPhonePairing(ctx, client.ID, phoneNum)
	if err != nil {
		uc.log.Error("Failed to start phone pairing", "client", client.ID, "error", err)
		if created {
			uc.sessions.Remove(client.ID)
			_ = uc.clients.SoftDelete(ctx, client.ID, uc.now())
		}
		reply(fmt.Sprintf("❌ Gagal meminta kode pairing untuk %s: %v", phoneNum, err))
		return
	}

	uc.mu.Lock()
	uc.pending[client.ID] = pendingPairing{adminReplyTo: adminReplyTo, phone: phoneNum}
	uc.mu.Unlock()

	target := phoneNum + "@s.whatsapp.net"
	codeMsg := fmt.Sprintf("🔗 Kode untuk menautkan WhatsApp ini ke wa-notif (*%s*):\n\n*%s*\n\n"+
		"Buka WhatsApp → Perangkat tertaut → Tautkan perangkat → Tautkan dengan nomor telepon, lalu masukkan kode di atas. Berlaku sekitar 2 menit.",
		client.Name, code)
	if !uc.send(ctx, entity.DefaultClientID, target, codeMsg) {
		reply(fmt.Sprintf("⚠️ Kode pairing untuk *%s* gagal dikirim ke %s. Sampaikan langsung: *%s* (berlaku ±2 menit).", client.Name, phoneNum, code))
		return
	}
	reply(fmt.Sprintf("📨 Kode pairing untuk *%s* (%s) dikirim ke %s. Berlaku sekitar 2 menit; bila kedaluwarsa, kirim #daftar %s lagi.",
		client.Name, client.ID, phoneNum, phoneNum))
}

func (uc *CommandUseCase) listClients(ctx context.Context) string {
	list, err := uc.clients.List(ctx)
	if err != nil {
		return "❌ Gagal membaca data klien."
	}
	if len(list) == 0 {
		return "Belum ada klien."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "👥 *Klien* (%d)", len(list))
	for _, c := range list {
		status := "belum ditautkan"
		if gw, ok := uc.sessions.Session(c.ID); ok && (c.JID != "" || gw.GetSessionStatus() == entity.StatusPairing) {
			status = string(gw.GetSessionStatus())
		}
		num := c.PhoneNumber()
		if num == "" {
			num = "-"
		}
		fmt.Fprintf(&b, "\n• %s — %s — %s — %s", c.ID, c.Name, num, status)
	}
	return b.String()
}

func (uc *CommandUseCase) deleteClient(ctx context.Context, args []string) string {
	if len(args) < 1 {
		return "Format: #hapus <id>\nLihat id dengan #klien."
	}
	id := strings.ToLower(args[0])
	if id == entity.DefaultClientID {
		return "❌ Klien default (nomor service) tidak bisa dihapus."
	}
	client, err := uc.clients.GetByID(ctx, id)
	if errors.Is(err, entity.ErrClientNotFound) {
		return "❌ Klien tidak ditemukan: " + id
	}
	if err != nil {
		return "❌ Gagal membaca data klien."
	}

	note := ""
	if gw, ok := uc.sessions.Session(id); ok && client.JID != "" {
		if err := gw.Logout(ctx); err != nil {
			uc.log.Warn("Logout during client delete failed", "client", id, "error", err)
			note = "\nPerangkat tertaut mungkin masih terlihat di HP pemilik; hapus manual dari menu Perangkat tertaut."
		}
	}
	uc.sessions.Remove(id)

	now := uc.now()
	active, _ := uc.tokens.ListActiveByClient(ctx, id, now)
	if err := uc.tokens.RevokeAll(ctx, id, now); err != nil {
		uc.log.Error("Failed to revoke tokens of deleted client", "client", id, "error", err)
		return "❌ Gagal mencabut token klien."
	}
	if err := uc.clients.SoftDelete(ctx, id, now); err != nil {
		return "❌ Gagal menghapus klien."
	}
	uc.mu.Lock()
	delete(uc.pending, id)
	uc.mu.Unlock()

	return fmt.Sprintf("🗑️ Klien *%s* (%s) dihapus: sesi dilepas dan %d token dicabut.%s", client.Name, id, len(active), note)
}

// ---- event pairing ----

func (uc *CommandUseCase) takePending(clientID string) (pendingPairing, bool) {
	uc.mu.Lock()
	defer uc.mu.Unlock()
	p, ok := uc.pending[clientID]
	delete(uc.pending, clientID)
	return p, ok
}

// HandlePaired: pairing berhasil untuk klien. Simpan JID, tunggu sesi
// tersambung, kirim token (bila klien belum punya) ke chat diri sendiri,
// dan beri tahu admin yang meminta.
func (uc *CommandUseCase) HandlePaired(clientID, jid string) {
	ctx, cancel := context.WithTimeout(context.Background(), uc.connectWait+time.Minute)
	defer cancel()

	pending, hasPending := uc.takePending(clientID)
	notifyAdmin := func(text string) {
		if hasPending {
			uc.send(ctx, entity.DefaultClientID, pending.adminReplyTo, text)
		}
	}

	if err := uc.clients.UpdateJID(ctx, clientID, jid); err != nil {
		uc.log.Error("Failed to store paired device for client", "client", clientID, "error", err)
		notifyAdmin(fmt.Sprintf("❌ Klien %s tertaut, tetapi gagal disimpan: %v", clientID, err))
		return
	}
	client, err := uc.clients.GetByID(ctx, clientID)
	if err != nil {
		uc.log.Error("Paired client not found", "client", clientID, "error", err)
		return
	}
	uc.log.Info("Client paired", "client", clientID)

	if !uc.waitConnected(ctx, clientID) {
		uc.log.Warn("Paired session did not connect in time; token not sent", "client", clientID)
		notifyAdmin(fmt.Sprintf("⚠️ *%s* (%s) sudah tertaut tetapi belum tersambung, jadi token belum dikirim. Setelah tersambung, pemilik nomor bisa kirim #token baru di chat ke diri sendiri.", client.Name, clientID))
		return
	}

	active, err := uc.tokens.ListActiveByClient(ctx, clientID, uc.now())
	if err != nil {
		uc.log.Error("Failed to read tokens", "client", clientID, "error", err)
		return
	}
	if len(active) > 0 {
		uc.sendToSelf(ctx, clientID, fmt.Sprintf("✅ Nomor ini tersambung kembali ke wa-notif sebagai *%s*. Token API yang ada tetap berlaku.\nKetik #help untuk daftar perintah.", client.Name))
	} else {
		plain, _, err := uc.issueToken(ctx, clientID)
		if err != nil {
			uc.log.Error("Failed to create token for paired client", "client", clientID, "error", err)
			notifyAdmin(fmt.Sprintf("❌ *%s* tertaut, tetapi gagal membuat token.", client.Name))
			return
		}
		intro := fmt.Sprintf("✅ Nomor ini sudah tertaut ke wa-notif sebagai *%s* (%s).\n\n"+
			"🔑 Token API ada di pesan berikutnya. Pakai sebagai header:\nAuthorization: Bearer <token>\n\n"+
			"Token tidak ditampilkan lagi; simpan baik-baik. Ketik #help untuk daftar perintah.", client.Name, clientID)
		if uc.sendToSelf(ctx, clientID, intro) {
			uc.sendToSelf(ctx, clientID, plain)
		}
	}
	notifyAdmin(fmt.Sprintf("✅ *%s* (%s, %s) berhasil ditautkan.", client.Name, clientID, client.PhoneNumber()))
}

func (uc *CommandUseCase) waitConnected(ctx context.Context, clientID string) bool {
	deadline := time.Now().Add(uc.connectWait)
	for {
		if gw, ok := uc.sessions.Session(clientID); ok && gw.IsConnected() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// HandlePairingExpired: kode pairing habis sebelum dimasukkan.
func (uc *CommandUseCase) HandlePairingExpired(clientID string) {
	p, ok := uc.takePending(clientID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uc.send(ctx, entity.DefaultClientID, p.adminReplyTo,
		fmt.Sprintf("⌛ Kode pairing untuk %s (%s) kedaluwarsa. Kirim #daftar %s lagi untuk kode baru.", p.phone, clientID, p.phone))
}

// ---- pengingat ----

// SendReminders mengirim pengingat untuk token lama yang akan kedaluwarsa
// dalam 1 jam tetapi masih dipakai. Dipanggil berkala (tiap menit).
func (uc *CommandUseCase) SendReminders(ctx context.Context) {
	now := uc.now()
	due, err := uc.tokens.ListNeedingReminder(ctx, now, reminderWindow, now.Add(-reminderUsedWithin))
	if err != nil {
		uc.log.Error("Failed to list tokens needing reminder", "error", err)
		return
	}
	for _, t := range due {
		client, err := uc.clients.GetByID(ctx, t.ClientID)
		if err != nil {
			continue
		}
		text := fmt.Sprintf("⚠️ Token lama %s… untuk *%s* masih dipakai (terakhir %s) dan akan nonaktif %s.\n"+
			"Perbarui konfigurasi aplikasi ke token terbaru sebelum itu.",
			t.Prefix, client.Name, formatTime(*t.LastUsedAt), formatTime(*t.ExpiresAt))
		if !uc.sendToSelf(ctx, t.ClientID, text) {
			continue // coba lagi di putaran berikutnya
		}
		if err := uc.tokens.MarkReminded(ctx, t.ID, now); err != nil {
			uc.log.Error("Failed to mark token reminded", "token", t.ID, "error", err)
		}
	}
}

// ---- format waktu ----

// wib: Indonesia tidak memakai DST; zona tetap juga tidak butuh tzdata
// (image distroless tidak memuatnya).
var wib = time.FixedZone("WIB", 7*3600)

var bulan = [...]string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}

// formatTime: mis. "19 Des 2026 14:05 WIB".
func formatTime(t time.Time) string {
	t = t.In(wib)
	return fmt.Sprintf("%d %s %d %02d:%02d WIB", t.Day(), bulan[t.Month()-1], t.Year(), t.Hour(), t.Minute())
}
