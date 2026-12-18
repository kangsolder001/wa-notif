package whatsapp

import (
	"context"
	"math/rand/v2"
	"time"
)

// reconnectTarget adalah bagian klien WhatsApp yang dipakai loop sambung ulang.
// Dipisah sebagai interface supaya loop bisa dites dengan klien palsu.
type reconnectTarget interface {
	// NeedsReconnect bernilai true bila ada sesi tersimpan (sudah pairing),
	// websocket tidak tersambung, dan sambung ulang tidak sedang dijeda
	// (mis. setelah StreamReplaced).
	NeedsReconnect() bool
	// TryConnect mencoba membuka koneksi sekali.
	TryConnect() error
}

type reconnectLogger interface {
	Infof(msg string, args ...any)
	Warnf(msg string, args ...any)
}

type reconnectConfig struct {
	// CheckInterval: jeda pemeriksaan saat koneksi sehat.
	CheckInterval time.Duration
	// MinBackoff dan MaxBackoff: jeda setelah percobaan gagal, berlipat dua
	// per kegagalan dan dibatasi MaxBackoff.
	MinBackoff time.Duration
	MaxBackoff time.Duration
	// Jitter: fraksi acak (+/-) yang ditambahkan ke backoff, mis. 0.2 = ±20%.
	Jitter float64
}

var defaultReconnectConfig = reconnectConfig{
	CheckInterval: 10 * time.Second,
	MinBackoff:    5 * time.Second,
	MaxBackoff:    5 * time.Minute,
	Jitter:        0.2,
}

// backoffDelay menghitung jeda sebelum percobaan berikutnya setelah
// `failures` kegagalan berturut-turut (failures >= 1).
func (c reconnectConfig) backoffDelay(failures int, rnd func() float64) time.Duration {
	d := c.MinBackoff
	for i := 1; i < failures && d < c.MaxBackoff; i++ {
		d *= 2
	}
	if d > c.MaxBackoff {
		d = c.MaxBackoff
	}
	if c.Jitter > 0 && rnd != nil {
		d += time.Duration(float64(d) * c.Jitter * (2*rnd() - 1))
	}
	if d <= 0 {
		d = c.MinBackoff
	}
	return d
}

// superviseConnection menjaga koneksi WhatsApp tetap hidup sampai ctx selesai.
// whatsmeow hanya menyambung ulang koneksi yang sempat terbentuk lalu putus;
// bila percobaan pertama saat start gagal (jaringan/DNS belum siap), tidak ada
// yang mencoba lagi. Loop ini menutup celah itu, dengan backoff eksponensial.
func superviseConnection(ctx context.Context, t reconnectTarget, cfg reconnectConfig, log reconnectLogger) {
	failures := 0
	delay := cfg.CheckInterval

	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		if !t.NeedsReconnect() {
			if failures > 0 {
				log.Infof("WhatsApp connection restored after %d failed attempt(s)", failures)
			}
			failures = 0
			delay = cfg.CheckInterval
			continue
		}

		if err := t.TryConnect(); err != nil {
			failures++
			delay = cfg.backoffDelay(failures, rand.Float64)
			log.Warnf("WhatsApp session DISCONNECTED: reconnect attempt %d failed, retrying in %s: %v",
				failures, delay.Round(time.Second), err)
			continue
		}

		log.Infof("WhatsApp reconnect attempt succeeded (after %d failure(s))", failures)
		failures = 0
		delay = cfg.CheckInterval
	}
}
