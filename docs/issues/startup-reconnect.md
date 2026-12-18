# Sesi WhatsApp tetap `DISCONNECTED` setelah gagal terhubung saat start

Status: diperbaiki di kode, belum dideploy ke myrpi · Ditemukan: 2026-12-18 (saat uji OTP dari SIMRS)

## Gejala

- `GET /api/v1/session/status` menjawab `DISCONNECTED` (`connected: false`), sedangkan `GET /health` tetap `{"status":"UP"}`.
- `POST /api/v1/messages/send` menjawab `503 WA_NOT_CONNECTED`. Klien (SIMRS `waengine`) melihatnya sebagai `provider_not_connected` dan mencoba ulang, tetapi tidak pernah pulih sendiri.
- Pulih hanya setelah `docker restart wa-notif-service`.

## Kejadian

1. **2026-12-03**: saat start, DNS container (`127.0.0.11`) gagal me-resolve `web.whatsapp.com`. Sesi tetap `DISCONNECTED` sekitar dua minggu tanpa ada yang tahu, karena `/health` bernilai `UP`.
2. **2026-12-18 09:55 WIB**: start ulang (boot Raspberry Pi), log: `WhatsApp initial connect warning (will retry automatically)` dengan galat `failed to dial whatsapp web websocket`. Kata "will retry automatically" ternyata tidak terjadi: sesi tetap `DISCONNECTED` sampai restart manual 11:31 WIB. Akibatnya OTP booking gagal terkirim dan dua booking kedaluwarsa.

Setelah restart manual, sesi langsung `CONNECTED` (sesi tersimpan di `./storage/wa_session.db` masih valid, jadi bukan masalah pairing).

## Penyebab dugaan

- Percobaan koneksi awal hanya dilakukan sekali. Bila gagal (jaringan atau DNS belum siap saat boot), tidak ada loop sambung ulang.
- `/health` hanya memeriksa proses HTTP, bukan status sesi WhatsApp.
- Selain itu ada galat sinkronisasi app-state-key dari whatsmeow di log; tidak menghalangi kirim, tetapi mengganggu pembacaan log.

## Usulan perbaikan

1. **Loop sambung ulang dengan backoff** (mis. 5 dtk, naik sampai 5 menit, dengan jitter) selama sesi tersimpan ada tetapi belum terhubung; berhenti bila sesi dicabut (logout) dan perlu pairing ulang.
2. **`/health` atau `/ready` mencerminkan sesi**: `UP` hanya bila terhubung (atau pisahkan: `/health` untuk proses, `/ready` untuk sesi), supaya pemantau dan Docker bisa bereaksi.
3. **Healthcheck di `docker-compose.yml`** yang memakai `/ready`, ditambah `restart: unless-stopped` (sudah ada) agar container yang tidak sehat ikut dipulihkan.
4. Opsional: `dns:` eksplisit pada layanan compose (mis. DNS router atau 1.1.1.1) dan `depends_on`/jeda start bila jaringan host belum siap saat boot.
5. Opsional: log peringatan berkala (atau metrik) selama sesi `DISCONNECTED`.

## Kriteria selesai

- Dengan jaringan mati saat start lalu menyala kembali, sesi menjadi `CONNECTED` sendiri tanpa restart.
- `/ready` bernilai tidak sehat selama `DISCONNECTED` dan sehat setelah terhubung.
- Tes untuk loop sambung ulang (klien whatsmeow palsu yang gagal N kali lalu berhasil).

## Dampak ke klien

SIMRS menandai pesan `queued` dengan `error_code=provider_not_connected` dan mengirim ulang saat sesi pulih, tetapi pesan OTP berumur pendek (15 menit), jadi gangguan beberapa menit saja sudah membuat OTP tidak berguna.

## Perbaikan (2026-12-18)

- `internal/adapter/whatsapp/reconnect.go`: loop sambung ulang (`RunReconnectLoop`), dijalankan dari `main.go`. Cek tiap 10 dtk; bila sesi sudah pairing tetapi websocket tidak tersambung, coba `Connect` dengan backoff 5 dtk → 10 → 20 → … maks 5 menit (jitter ±20%), dan log `WARN` di setiap kegagalan. Tidak mencoba bila belum pairing/sudah logout (`Store.ID == nil`) atau setelah `StreamReplaced` (supaya tidak saling rebut dengan instance lain); jeda itu lepas lagi begitu ada event `Connected`.
- `GET /ready`: `200 {"status":"UP","whatsapp":"CONNECTED"}` atau `503 {"status":"DOWN","whatsapp":"<status>"}`. `/health` tetap liveness proses.
- `wa-notif healthcheck`: subcommand yang memanggil `/ready` (image distroless tidak punya curl), dipakai `healthcheck:` di kedua `docker-compose.yml`.
- Tes: `reconnect_test.go` (klien palsu gagal 5× lalu berhasil, tidak mencoba saat tidak perlu, berhenti saat ctx batal, backoff) dan `session_handler_test.go` (`/ready`).

Tidak dikerjakan: `dns:` eksplisit di compose (butuh keputusan DNS mana yang dipakai di jaringan Pi). Catatan: Docker non-Swarm tidak me-restart container `unhealthy`, jadi healthcheck berfungsi untuk pemantauan; pemulihannya dilakukan loop di atas.
