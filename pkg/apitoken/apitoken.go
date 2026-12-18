// Package apitoken membuat dan meng-hash bearer token klien.
package apitoken

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

const (
	prefix      = "wn_"
	randomBytes = 32
	// DisplayLen: panjang awalan token yang boleh ditampilkan (mis. "wn_8f3kQx").
	DisplayLen = 9
)

// Generate membuat token acak baru. Kembalikan token asli (hanya untuk
// diserahkan ke pemilik), hash-nya (untuk disimpan), dan awalan untuk tampilan.
func Generate() (plain string, hash []byte, display string, err error) {
	b := make([]byte, randomBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, "", fmt.Errorf("generate token: %w", err)
	}
	plain = prefix + base64.RawURLEncoding.EncodeToString(b)
	return plain, Hash(plain), Display(plain), nil
}

// Hash: sha256 token. Token berentropi 256 bit, jadi tidak perlu KDF lambat.
func Hash(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

// Display mengembalikan awalan token yang aman ditampilkan.
func Display(plain string) string {
	if len(plain) <= DisplayLen {
		return plain
	}
	return plain[:DisplayLen]
}
