# Rancangan: banyak akun WhatsApp (satu akun per klien)

Status: disetujui, implementasi bertahap · 2026-12-18

## Tujuan

- Satu service wa-notif melayani banyak klien (mis. SIMRS, photo-annotated). Tiap klien punya nomor WhatsApp sendiri.
- Admin mendaftarkan klien lewat perintah WhatsApp; pemilik nomor menautkan dengan **kode pairing** di HP-nya sendiri, tanpa admin mengedit `config.json` atau me-restart service.
- Token API klien dikirim ke nomor itu sendiri (chat "Pesan ke diri sendiri"), karena pemegang HP adalah pemilik sesi.
- Klien lama (satu sesi + `bearer_token`) tetap jalan tanpa perubahan.

## Konsep

| Istilah | Arti |
| :--- | :--- |
| Klien | Satu aplikasi pemakai, terikat ke tepat satu nomor WhatsApp (JID) |
| Sesi | Satu `whatsmeow.Client` + device store milik klien |
| Klien `default` | Nomor service: hasil migrasi versi satu sesi, pairing lewat QR di halaman web |
| Token klien | Bearer token untuk API kirim pesan; menentukan sesi pengirim |
| Admin | Nomor `default` (chat ke diri sendiri) dan nomor di `auth.admin_numbers` |

Pengirim ditentukan oleh token, bukan oleh field di body. API kirim pesan tidak berubah.

## Alur

### 1. Pendaftaran klien (oleh admin, dengan kode pairing)

QR tidak dikirim lewat chat: QR harus di-scan dengan kamera HP yang mau ditautkan, jadi tidak bisa ditampilkan di HP itu sendiri, dan QR berganti tiap 20 detik. Sebagai gantinya dipakai fitur WhatsApp "Tautkan dengan nomor telepon" (`PairPhone` di whatsmeow).

1. Admin mengirim ke nomor service: `#daftar 6281234567890 SIMRS RS X`.
2. Service membuat klien (atau memakai klien yang sudah ada untuk nomor itu bila sesinya terputus), menyiapkan device baru, lalu meminta kode pairing untuk nomor tersebut. WhatsApp juga memunculkan notifikasi di HP target.
3. Kode dikirim dari nomor service ke nomor target:
   > 🔗 Kode untuk menautkan WhatsApp ini ke wa-notif (*SIMRS RS X*): *ABCD-EFGH*
   > Buka WhatsApp → Perangkat tertaut → Tautkan perangkat → Tautkan dengan nomor telepon, lalu masukkan kode. Berlaku ±2 menit.
4. Pemilik nomor memasukkan kode. Setelah `PairSuccess` dan sesi tersambung:
   - JID device disimpan ke klien.
   - Bila klien belum punya token aktif: buat token dan kirim ke chat diri sendiri nomor itu (pesan penjelasan + pesan berisi token saja, supaya mudah disalin).
   - Bila sudah punya (pairing ulang): token lama tetap berlaku, hanya kirim pemberitahuan.
   - Admin yang meminta mendapat konfirmasi.
5. Kode kedaluwarsa (whatsmeow menutup koneksi pairing setelah ±160 detik): admin diberi tahu, dan cukup kirim `#daftar` lagi.

Kode pairing hanya berlaku di nomor yang dituju, jadi klien pasti terikat ke nomor yang dimaksud admin. Tidak ada halaman pairing yang terbuka di LAN untuk klien baru.

Klien `default` tetap pairing lewat QR di halaman web (`/login`), seperti sebelumnya. Pada instalasi baru tanpa `bearer_token`, token klien `default` dibuat dan dikirim ke chat diri sendiri setelah pairing.

### 2. Perintah WhatsApp

Hanya pesan teks yang diawali `#`, bukan dari grup. Pesan yang lebih tua dari 5 menit (mis. terkirim saat service mati) diabaikan, supaya perintah tidak dijalankan belakangan. Pesan dari nomor yang bukan admin ke nomor service diabaikan tanpa balasan.

**Perintah klien** (chat ke diri sendiri di nomor klien, termasuk `default`):

| Perintah | Efek |
| :--- | :--- |
| `#help` | Daftar perintah yang tersedia di chat itu |
| `#status` | Status sesi, token aktif (awalan, kedaluwarsa, terakhir dipakai) |
| `#token baru` | Buat token baru dan kirim. Token lama **tetap berlaku 24 jam** (masa transisi), lalu kedaluwarsa otomatis. Paling sering sekali per menit. |
| `#cabut lama` | Cabut semua token kecuali yang terbaru, **saat itu juga** (untuk kasus token bocor). |

**Perintah admin** (nomor `default` di chat ke diri sendiri, atau nomor `auth.admin_numbers` yang mengirim ke nomor service):

| Perintah | Efek |
| :--- | :--- |
| `#help` | Daftar perintah |
| `#daftar <nomor> <nama>` | Daftarkan klien dan kirim kode pairing ke nomornya |
| `#klien` | Daftar klien: id, nama, nomor, status sesi |
| `#hapus <id>` | Logout sesi klien, cabut semua tokennya, hapus klien (`default` tidak bisa dihapus) |

Rotasi bertahap:

```
#token baru
→ 🔑 Token baru dibuat. Token lama (wn_8f3kQx…) masih berlaku sampai 19 Des 2026 14:05 WIB.
  Perbarui konfigurasi aplikasi sebelum itu, atau kirim #cabut lama untuk menonaktifkannya sekarang.
→ wn_…   (pesan terpisah, hanya token)
```

Pengingat: 1 jam sebelum token lama kedaluwarsa, **bila token itu masih dipakai dalam 24 jam terakhir**, kirim peringatan ke chat diri sendiri ("token lama masih dipakai, terakhir 14:01 WIB, akan nonaktif 15:05 WIB"). Sekali per token.

`#token baru` berkali-kali: setiap rotasi memberi semua token lama yang belum kedaluwarsa batas waktu paling lambat `sekarang + 24 jam` (batas yang lebih awal tidak diperpanjang).

Nomor pengirim: WhatsApp bisa menyamarkan pengirim sebagai LID. Nomor asli diambil dari `SenderAlt` atau pemetaan LID→nomor di store whatsmeow; pesan yang nomornya tidak bisa dipastikan diabaikan.

### 3. Kirim pesan

Tidak berubah bagi klien: `POST /api/v1/messages/send` dengan token klien. Middleware memetakan token → klien → sesi, menolak bila token tidak dikenal, dicabut, atau kedaluwarsa (`401`). Sesi klien tidak tersambung → `503 WA_NOT_CONNECTED` seperti sekarang. `default_recipient` diambil dari klien.

## API HTTP

| Method | Endpoint | Auth | Keterangan |
| :--- | :--- | :--- | :--- |
| `POST` | `/api/v1/messages/send` | token klien | tidak berubah |
| `POST` | `/api/v1/messages/send-media` | token klien | tidak berubah |
| `POST` | `/api/v1/session/logout` | token klien | logout sesi milik klien itu |
| `GET` | `/api/v1/session/status` | token klien opsional | dengan token: status sesi klien itu (token salah → `401`); tanpa token: klien `default` (halaman pairing) |
| `GET` | `/api/v1/session/qr` | publik | QR pairing klien `default` (halaman pairing) |
| `GET` | `/health` | publik | liveness |
| `GET` | `/ready` | publik | `200` bila semua sesi tersambung, `503` bila ada yang tidak; body memuat status per klien (id dan status saja, tanpa nomor) |

Endpoint admin HTTP (`/api/v1/admin/...`) ditunda; administrasi lewat perintah WhatsApp.

## Data

Tabel di SQLite yang sama dengan sesi whatsmeow (`wa_session.db`), prefiks `wn_`, waktu sebagai INTEGER milidetik Unix:

```sql
CREATE TABLE wn_clients (
  id                TEXT PRIMARY KEY,      -- slug dari nama
  name              TEXT NOT NULL,
  jid               TEXT UNIQUE,           -- device JID, terisi setelah pairing; NULL setelah dihapus
  default_recipient TEXT NOT NULL DEFAULT '',
  created_at        INTEGER NOT NULL,
  deleted_at        INTEGER
);

CREATE TABLE wn_tokens (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  client_id    TEXT NOT NULL REFERENCES wn_clients(id),
  token_hash   BLOB NOT NULL UNIQUE,       -- sha256(token)
  prefix       TEXT NOT NULL,              -- awalan untuk ditampilkan ("legacy" untuk token impor)
  created_at   INTEGER NOT NULL,
  expires_at   INTEGER,                    -- NULL = tidak kedaluwarsa
  revoked_at   INTEGER,
  last_used_at INTEGER,
  reminded_at  INTEGER                     -- pengingat kedaluwarsa sudah dikirim
);
```

- Token: `wn_` + 32 byte acak (`crypto/rand`), base64url. Disimpan sebagai sha256 (entropi tinggi, tidak perlu bcrypt). Perbandingan lewat lookup hash.
- `last_used_at` ditulis paling sering sekali per menit per token.
- Permintaan pairing yang sedang berjalan (siapa admin yang meminta) disimpan di memori saja.

## Komponen kode

- `SessionManager` (adapter whatsapp): map `client_id → *WhatsmeowAdapter`, loop sambung ulang per sesi, rate limit per sesi. Sesi `default` yang belum pairing langsung menampilkan QR; klien lain yang belum pairing menunggu `#daftar`.
- `WhatsmeowAdapter`: satu sesi; meneruskan pesan perintah (`#…`) dan event pairing ke manager.
- `CommandUseCase`: perintah klien dan admin, pendaftaran, pengiriman token setelah pairing, pengingat kedaluwarsa (job tiap menit).
- `AuthUseCase` + middleware: token klien → klien di context. Tidak ada mode "token kosong = semua boleh".

## Migrasi dari versi satu sesi

Saat start, bila `wn_clients` kosong: buat klien `default` (nama "Default") dengan device yang sudah ada, `whatsapp.default_recipient`, dan `auth.bearer_token` diimpor sebagai token tanpa kedaluwarsa. SIMRS terus memakai token lamanya; rotasi kapan saja lewat `#token baru`.

Setelah migrasi `auth.bearer_token` tidak dibaca lagi (peringatan di log bila diubah). `whatsapp.default_recipient` disamakan ke klien `default` di setiap start.

`config.json`:

```json
"auth": {
  "bearer_token": "…",                      // hanya dibaca saat migrasi pertama
  "admin_numbers": ["6281111111111"]        // nomor yang boleh mengirim perintah admin
}
```

## Keamanan

- Pendaftaran hanya bisa dimulai admin; kode pairing terikat ke nomor tujuan.
- Token klien terisolasi: tidak bisa melihat atau mengirim lewat sesi klien lain.
- Token ada di riwayat chat WhatsApp pemilik (termasuk backup). Diterima, dengan rotasi + `#cabut lama` sebagai penanganan bila bocor.
- Perintah klien bisa dikirim dari device tertaut lain milik akun yang sama (mis. WhatsApp Web pemilik): pemiliknya sama, diterima.
- `/api/v1/session/qr` tetap publik untuk pairing klien `default`. Siapa pun di LAN yang membukanya saat `default` belum tersambung bisa menautkan nomornya sebagai nomor service; risiko yang sama dengan versi sebelumnya.

## Resource (Raspberry Pi)

Limit sekarang `memory: 100m`. Ukur pemakaian per sesi tambahan setelah implementasi; perkiraan awal naikkan ke `256m` untuk 3 sampai 5 klien.

## Tahapan implementasi

1. ✅ Repository + skema `wn_*` + migrasi klien `default`.
2. ✅ `SessionManager` + middleware token klien; API kirim pesan memakai sesi dari token; `/ready` per sesi.
3. Perintah WhatsApp: admin (`#daftar`, `#klien`, `#hapus`), klien (`#status`, `#token baru`, `#cabut lama`), `#help`; kode pairing; token dikirim setelah pairing; pengingat kedaluwarsa.
4. Limit memori di compose setelah diukur; endpoint admin HTTP bila diperlukan.

## Keputusan (2026-12-18)

- Masa transisi rotasi token: 24 jam.
- Tidak ada allowlist nomor klien.
- Pendaftaran klien hanya lewat perintah admin + kode pairing (bukan QR lewat chat, bukan halaman pairing terbuka). Klien non-default tidak punya halaman pairing web.
- Admin: nomor `default` (chat ke diri sendiri) + `auth.admin_numbers`.
- Ada `#help`.
