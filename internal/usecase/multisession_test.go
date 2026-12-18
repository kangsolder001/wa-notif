package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/usecase/dto"
	"wa-notif/pkg/apitoken"
)

func TestSendMessage_UsesSessionOfClient(t *testing.T) {
	simrs := &fakeGateway{connected: true}
	photo := &fakeGateway{connected: true}
	uc := NewSendMessageUseCase(fakeSessions{"simrs": simrs, "photo": photo})

	client := &entity.Client{ID: "photo", DefaultRecipient: "081234567890"}
	res, err := uc.SendTextMessage(context.Background(), client, dto.SendMessageRequest{Message: "halo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(photo.sent) != 1 || len(simrs.sent) != 0 {
		t.Fatalf("sent via wrong session: photo=%d simrs=%d", len(photo.sent), len(simrs.sent))
	}
	if res.To != "6281234567890@s.whatsapp.net" {
		t.Fatalf("default recipient of client not used, to=%s", res.To)
	}
}

func TestSendMessage_NotConnectedOrNoSession(t *testing.T) {
	uc := NewSendMessageUseCase(fakeSessions{"simrs": {connected: false}})
	req := dto.SendMessageRequest{To: "081234567890", Message: "halo"}

	for _, id := range []string{"simrs", "unknown"} {
		_, err := uc.SendTextMessage(context.Background(), &entity.Client{ID: id}, req)
		if !errors.Is(err, ErrNotConnected) {
			t.Errorf("client %s: want ErrNotConnected, got %v", id, err)
		}
	}
}

func TestReadiness(t *testing.T) {
	ready, st := NewSessionUseCase(fakeSessions{"a": {connected: true}, "b": {connected: false}}).Readiness()
	if ready || st["a"] != "CONNECTED" || st["b"] != "DISCONNECTED" {
		t.Fatalf("ready=%v statuses=%v", ready, st)
	}
	if ready, _ := NewSessionUseCase(fakeSessions{"a": {connected: true}}).Readiness(); !ready {
		t.Fatal("want ready when all sessions connected")
	}
	if ready, _ := NewSessionUseCase(fakeSessions{}).Readiness(); ready {
		t.Fatal("want not ready without sessions")
	}
}

func TestLogout_OnlyOwnSession(t *testing.T) {
	a, b := &fakeGateway{connected: true}, &fakeGateway{connected: true}
	if err := NewSessionUseCase(fakeSessions{"a": a, "b": b}).Logout(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if !a.loggedOut || b.loggedOut {
		t.Fatalf("a.loggedOut=%v b.loggedOut=%v", a.loggedOut, b.loggedOut)
	}
}

func TestAuthenticate(t *testing.T) {
	ctx := context.Background()
	_, clients, tokens := newBootstrap(t)
	for _, id := range []string{"simrs", "photo"} {
		if err := clients.Create(ctx, &entity.Client{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(clientID string, expires *time.Time) string {
		plain, hash, prefix, err := apitoken.Generate()
		if err != nil {
			t.Fatal(err)
		}
		if err := tokens.Create(ctx, &entity.APIToken{ClientID: clientID, Hash: hash, Prefix: prefix, ExpiresAt: expires}); err != nil {
			t.Fatal(err)
		}
		return plain
	}
	past := time.Now().Add(-time.Minute)
	simrsTok := mk("simrs", nil)
	photoTok := mk("photo", nil)
	expiredTok := mk("simrs", &past)

	uc := NewAuthUseCase(clients, tokens)

	for tok, want := range map[string]string{simrsTok: "simrs", " " + photoTok + " ": "photo"} {
		c, err := uc.Authenticate(ctx, tok)
		if err != nil || c.ID != want {
			t.Errorf("Authenticate -> %v, %v; want %s", c, err, want)
		}
	}
	for name, tok := range map[string]string{"empty": "", "unknown": "wn_nope", "expired": expiredTok} {
		if _, err := uc.Authenticate(ctx, tok); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%s: want ErrUnauthorized, got %v", name, err)
		}
	}

	// last_used_at tercatat.
	got, err := tokens.FindActiveByHash(ctx, apitoken.Hash(simrsTok), time.Now())
	if err != nil || got.LastUsedAt == nil {
		t.Fatalf("last_used_at not recorded: %+v, %v", got, err)
	}
}
