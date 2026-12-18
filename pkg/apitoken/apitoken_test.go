package apitoken

import (
	"bytes"
	"strings"
	"testing"
)

func TestGenerate(t *testing.T) {
	plain, hash, display, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, "wn_") || len(plain) != 3+43 {
		t.Fatalf("unexpected token format %q (len %d)", plain, len(plain))
	}
	if !bytes.Equal(hash, Hash(plain)) {
		t.Fatal("hash does not match Hash(plain)")
	}
	if display != plain[:DisplayLen] {
		t.Fatalf("display %q", display)
	}

	other, _, _, _ := Generate()
	if other == plain {
		t.Fatal("two generated tokens are equal")
	}
}
