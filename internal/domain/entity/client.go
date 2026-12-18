package entity

import (
	"errors"
	"strings"
	"time"
)

// DefaultClientID adalah klien hasil migrasi dari versi satu sesi.
const DefaultClientID = "default"

var (
	ErrClientNotFound = errors.New("client not found")
	ErrTokenNotFound  = errors.New("api token not found")
)

// Client adalah satu aplikasi pemakai, terikat ke tepat satu nomor WhatsApp.
type Client struct {
	ID               string
	Name             string
	JID              string // device JID whatsmeow (AD-JID); kosong bila belum pairing
	Phone            string // nomor yang didaftarkan admin (angka saja); kosong untuk klien default
	DefaultRecipient string
	CreatedAt        time.Time
	DeletedAt        *time.Time
}

// PhoneNumber: nomor klien, dari JID bila sudah pairing, selain itu dari Phone.
func (c *Client) PhoneNumber() string {
	if c.JID != "" {
		user := c.JID
		if i := strings.IndexAny(user, ":@"); i >= 0 {
			user = user[:i]
		}
		return user
	}
	return c.Phone
}

// APIToken adalah bearer token milik klien. Yang disimpan hanya hash-nya.
type APIToken struct {
	ID         int64
	ClientID   string
	Hash       []byte
	Prefix     string // beberapa karakter awal token, untuk ditampilkan
	CreatedAt  time.Time
	ExpiresAt  *time.Time // nil = tidak kedaluwarsa
	RevokedAt  *time.Time
	LastUsedAt *time.Time
}

// ActiveAt: token belum dicabut dan belum kedaluwarsa pada waktu t.
func (t *APIToken) ActiveAt(now time.Time) bool {
	if t.RevokedAt != nil {
		return false
	}
	return t.ExpiresAt == nil || now.Before(*t.ExpiresAt)
}
