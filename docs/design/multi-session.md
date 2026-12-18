# Rancangan: banyak akun WhatsApp (satu akun per klien)

Status: disetujui, implementasi bertahap · 2026-12-18

## Tujuan

- Satu service wa-notif melayani banyak klien (mis. SIMRS, photo-annotated). Tiap klien punya nomor WhatsApp sendiri.
- Klien didaftarkan dengan scan QR dari HP-nya sendiri, tanpa admin mengedit `config.json` atau me-restart service.
- Token API klien dikirim ke nomor itu sendiri (chat "Pesan ke diri sendiri"), karena pemegang HP adalah pemilik sesi.
- Klien lama (satu sesi + `bearer_token`) tetap jalan tanpa perubahan.

## Konsep

| Istilah | Arti |
| :--- | :--- |
| Klien | Satu aplikasi pemakai, terikat ke tepat satu nomor WhatsApp (JID) |
| Sesi | Satu `whatsmeow.Client` + device store milik klien |
| Token klien | Bearer token untuk API kirim pesan; menentukan sesi pengirim |
| Token admin | Dari `config.json` (`auth.admin_token`); mengelola klien dan undangan |
| Undangan | Kode sekali pakai yang membuka halaman pairing, dibuat admin |

Pengirim ditentukan oleh token, bukan oleh field di body. API kirim pesan tidak berubah.

## Alur

### 1. Pendaftaran klien (pairing)

1. Admin membuat undangan: `POST /api/v1/admin/invites` `{"name":"SIMRS RS X","default_recipient":"62812..."}`.
   Balasan berisi link `http://<host>:3030/pair?invite=<kode>`, berlaku 15 menit, sekali pakai.
2. Link dibuka (oleh admin atau pemilik HP), halaman menampilkan QR untuk device baru (`container.NewDevice()`).
3. Pemilik HP scan QR. Setelah `PairSuccess` + `Connected`:
   - Bila JID belum terdaftar: buat klien baru.
   - Bila JID sudah terdaftar (pairing ulang setelah logout): pakai klien yang sama.
4. Service membuat token dan mengirimnya ke nomor itu sendiri:
   > 🔑 Token API wa-notif untuk *SIMRS RS X*:
   > `wn_…`
   > Pakai sebagai header `Authorization: Bearer <token>`. Token ini tidak ditampilkan lagi.
   > Perintah: `#token baru`, `#cabut lama`, `#status`.
5. Undangan ditandai terpakai.

Tanpa undangan yang valid, halaman pairing tidak menampilkan QR. Endpoint QR publik yang sekarang (`GET /api/v1/session/qr`) dihapus.

### 2. Perintah lewat chat ke diri sendiri

Diproses hanya bila pesan `IsFromMe` **dan** chat-nya adalah JID akun itu sendiri. Pesan dari orang lain diabaikan. Batas: 1 perintah per 30 detik per klien.

| Perintah | Efek |
| :--- | :--- |
| `#token baru` | Buat token baru dan kirim. Token lama **tetap berlaku 24 jam** (masa transisi), lalu kedaluwarsa otomatis. |
| `#cabut lama` | Cabut semua token kecuali yang terbaru, **saat itu juga** (untuk kasus token bocor). |
| `#status` | Balas status sesi, jumlah token aktif dan kapan kedaluwarsa, pemakaian terakhir. |

Rotasi bertahap:

```
#token baru
→ 🔑 Token baru: wn_new…
  Token lama (wn_8f3k…) masih berlaku sampai 19 Des 2026 14:05 WIB.
  Perbarui konfigurasi aplikasi sebelum itu, atau kirim #cabut lama untuk menonaktifkannya sekarang.
```

Pengingat: 1 jam sebelum token lama kedaluwarsa, **bila token itu masih dipakai dalam 24 jam terakhir**, kirim peringatan ke diri sendiri ("token lama masih dipakai, terakhir 14:01 WIB, akan nonaktif 15:05 WIB"). Ini menangkap aplikasi yang lupa diperbarui.

`#token baru` berkali-kali: setiap rotasi memberi semua token lama yang belum kedaluwarsa batas waktu paling lambat `sekarang + 24 jam` (batas yang lebih awal tidak diperpanjang).

### 3. Kirim pesan

Tidak berubah bagi klien: `POST /api/v1/messages/send` dengan token klien. Middleware memetakan token → klien → sesi, menolak bila token tidak dikenal, dicabut, atau kedaluwarsa (`401`). Sesi klien tidak tersambung → `503 WA_NOT_CONNECTED` seperti sekarang. `default_recipient` diambil dari klien.

## API

| Method | Endpoint | Auth | Keterangan |
| :--- | :--- | :--- | :--- |
| `POST` | `/api/v1/messages/send` | token klien | tidak berubah |
| `POST` | `/api/v1/messages/send-media` | token klien | tidak berubah |
| `GET` | `/api/v1/session/status` | token klien | status sesi milik klien itu |
| `POST` | `/api/v1/session/logout` | token klien | logout sesi milik klien itu |
| `GET` | `/pair?invite=…` | kode undangan | halaman pairing |
| `GET` | `/api/v1/pair/qr?invite=…` | kode undangan | QR untuk halaman pairing |
| `POST` | `/api/v1/admin/invites` | token admin | buat undangan |
| `GET` | `/api/v1/admin/clients` | token admin | daftar klien + status sesi |
| `POST` | `/api/v1/admin/clients/{id}/rotate` | token admin | sama dengan `#token baru` (token dikirim ke nomor klien, bukan di balasan API) |
| `DELETE` | `/api/v1/admin/clients/{id}` | token admin | logout sesi + cabut semua token |
| `GET` | `/health` | publik | liveness, tidak berubah |
| `GET` | `/ready` | publik | `200` bila semua sesi aktif tersambung, `503` bila ada yang tidak; body memuat status per klien (id dan status saja, tanpa nomor) |

## Data

Tabel baru di SQLite yang sama dengan sesi whatsmeow (`wa_session.db`), prefiks `wn_`:

```sql
CREATE TABLE wn_clients (
  id                TEXT PRIMARY KEY,      -- slug/uuid
  name              TEXT NOT NULL,
  jid               TEXT UNIQUE,           -- terisi setelah pairing
  default_recipient TEXT,
  created_at        TIMESTAMP NOT NULL,
  deleted_at        TIMESTAMP
);

CREATE TABLE wn_tokens (
  id           INTEGER PRIMARY KEY,
  client_id    TEXT NOT NULL REFERENCES wn_clients(id),
  token_hash   BLOB NOT NULL UNIQUE,       -- sha256(token)
  prefix       TEXT NOT NULL,              -- 8 karakter awal, untuk ditampilkan
  created_at   TIMESTAMP NOT NULL,
  expires_at   TIMESTAMP,                  -- NULL = tidak kedaluwarsa
  revoked_at   TIMESTAMP,
  last_used_at TIMESTAMP
);

CREATE TABLE wn_invites (
  code_hash         BLOB PRIMARY KEY,      -- sha256(kode)
  name              TEXT NOT NULL,
  default_recipient TEXT,
  expires_at        TIMESTAMP NOT NULL,
  used_at           TIMESTAMP,
  client_id         TEXT
);
```

- Token: `wn_` + 32 byte acak (`crypto/rand`), base64url. Disimpan sebagai sha256 (entropi tinggi, tidak perlu bcrypt). Perbandingan lewat lookup hash.
- `last_used_at` ditulis paling sering sekali per menit per token (hindari tulis SQLite di tiap request).

## Komponen kode

- `SessionManager` (adapter whatsapp): map `client_id → *WhatsmeowAdapter`. Saat start memuat semua klien aktif dan device-nya (`container.GetDevice(jid)`), menjalankan `RunReconnectLoop` per sesi. Rate limit per sesi.
- `WhatsmeowAdapter` tetap satu sesi, ditambah handler event pesan untuk perintah diri sendiri.
- Repository baru: `ClientRepository`, `TokenRepository`, `InviteRepository` (interface di `domain/repository`, implementasi SQLite).
- Use case: `PairingUseCase` (undangan → device baru → klien + token), `TokenUseCase` (buat, rotasi, cabut, kedaluwarsa, pengingat), `SendMessageUseCase` menerima klien dari context.
- Middleware: `RequireClient` (token klien → klien di context), `RequireAdmin` (token admin, `crypto/subtle.ConstantTimeCompare`). Tidak ada lagi mode "token kosong = semua boleh".
- Job berkala (tiap menit): kirim pengingat kedaluwarsa, bersihkan undangan kedaluwarsa.

## Migrasi dari versi satu sesi

Saat start, bila `wn_clients` kosong:

1. Bila ada device tersimpan dan `auth.bearer_token` terisi: buat klien `default` (nama "Default", `default_recipient` dari `whatsapp.default_recipient`), `jid` dari device, dan impor `bearer_token` sebagai token tanpa kedaluwarsa.
2. SIMRS terus memakai token lamanya tanpa perubahan. Rotasi kapan saja lewat `#token baru`.

`config.json` baru:

```json
"auth": {
  "admin_token": "…",
  "bearer_token": "…"      // hanya dibaca untuk migrasi; boleh dihapus setelahnya
}
```

## Keamanan

- QR hanya bisa diambil dengan undangan valid, jadi orang di LAN tidak bisa menautkan nomornya sendiri.
- Token klien terisolasi: tidak bisa melihat atau mengirim lewat sesi klien lain.
- Token ada di riwayat chat WhatsApp pemilik (termasuk backup). Diterima, dengan rotasi + `#cabut lama` sebagai penanganan bila bocor.
- Perintah chat bisa dikirim dari device tertaut lain milik akun yang sama (mis. WhatsApp Web pemilik), sama pemiliknya, diterima.
- Query `?token=` untuk Web UI dihapus; halaman pairing memakai kode undangan.

## Resource (Raspberry Pi)

Limit sekarang `memory: 100m`. Ukur pemakaian per sesi tambahan setelah implementasi; perkiraan awal naikkan ke `256m` untuk 3 sampai 5 klien.

## Tahapan implementasi

1. Repository + skema `wn_*` + migrasi klien `default` (tanpa perubahan perilaku API).
2. `SessionManager` + middleware token klien; API kirim pesan memakai sesi dari token.
3. Undangan + halaman pairing + pengiriman token ke diri sendiri; hapus QR publik.
4. Perintah chat (`#token baru`, `#cabut lama`, `#status`) + masa transisi + pengingat.
5. Endpoint admin, `/ready` per sesi, README/OpenAPI, limit memori di compose.

Tiap tahap disertai tes dan bisa di-deploy sendiri-sendiri.

## Keputusan (2026-12-18)

- Masa transisi rotasi token: 24 jam.
- Tidak ada allowlist nomor; siapa saja yang bisa membuka halaman pairing boleh mendaftar. Service dipakai di jaringan lokal.
- Belum diputuskan: perlu kode undangan atau pairing terbuka di LAN (port 3030 di `deploy/docker-compose.yml` terbuka ke LAN). Diputuskan sebelum tahap 3.
