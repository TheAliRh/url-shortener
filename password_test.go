package main

import (
	"context"
	"strings"
	"testing"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	ctx := context.Background()

	hash, err := hashPassword(ctx, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("unexpected hash format: %.40s", hash)
	}
	if strings.Contains(hash, "correct horse") {
		t.Error("hash contains the plaintext password")
	}

	ok, err := verifyPassword(ctx, hash, "correct horse battery")
	if err != nil || !ok {
		t.Errorf("right password: ok=%v err=%v, want true,nil", ok, err)
	}

	for _, wrong := range []string{"correct horse batter", "Correct horse battery", "", " correct horse battery"} {
		ok, err := verifyPassword(ctx, hash, wrong)
		if err != nil || ok {
			t.Errorf("wrong password %q: ok=%v err=%v, want false,nil", wrong, ok, err)
		}
	}
}

func TestPasswordHashIsSalted(t *testing.T) {
	ctx := context.Background()
	a, _ := hashPassword(ctx, "same password!!")
	b, _ := hashPassword(ctx, "same password!!")
	if a == b {
		t.Error("two hashes of the same password are identical: the salt is not random")
	}
}

func TestVerifyPasswordRejectsMalformedHashes(t *testing.T) {
	ctx := context.Background()
	bad := []string{
		"",
		"plaintext",
		"$bcrypt$v=19$m=1,t=1,p=1$c2FsdA$aGFzaA",
		"$argon2id$v=18$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNo",
		"$argon2id$v=19$garbage$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=19456,t=2,p=1$!!!$aGFzaA",
	}
	for _, h := range bad {
		ok, err := verifyPassword(ctx, h, "whatever")
		if ok || err == nil {
			t.Errorf("verifyPassword(%.30q) = ok=%v err=%v, want false and an error", h, ok, err)
		}
	}
}

func TestHashPasswordHonoursCancelledContextWhenBusy(t *testing.T) {
	// Fill every hashing slot, then a cancelled caller must give up instead of waiting.
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	defer func() {
		for range cap(hashSlots) {
			<-hashSlots
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := hashPassword(ctx, "irrelevant-password"); err == nil {
		t.Error("hashPassword returned nil error with a cancelled context and no free slot")
	}
}
