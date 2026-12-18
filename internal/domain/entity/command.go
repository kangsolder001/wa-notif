package entity

import "time"

// IncomingMessage adalah pesan teks masuk yang mungkin berisi perintah (#…).
type IncomingMessage struct {
	// Text: isi pesan, sudah di-trim.
	Text string
	// SelfChat: dikirim pemilik nomor ke chat dirinya sendiri.
	SelfChat bool
	// SenderPhone: nomor pengirim (mis. "6281234567890") bila bukan SelfChat.
	SenderPhone string
	// ReplyTo: JID chat untuk membalas.
	ReplyTo   string
	Timestamp time.Time
}
