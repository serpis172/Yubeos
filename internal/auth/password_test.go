package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestHashAndCheckPassword(t *testing.T) {
	const pw = "correct horse battery staple"
	hash, err := HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("hash = %q", hash)
	}
	if !CheckPassword(hash, pw) {
		t.Fatal("the right password must verify")
	}
	if CheckPassword(hash, pw+"!") || CheckPassword(hash, "") {
		t.Fatal("a wrong password verified")
	}
	// A fresh salt for every hash: two hashes of the same password differ, and both verify.
	other, err := HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	if other == hash {
		t.Fatal("the salt was reused")
	}
	if !CheckPassword(other, pw) {
		t.Fatal("the second hash does not verify")
	}
}

func TestCheckPasswordRefusesMalformedHashes(t *testing.T) {
	for _, enc := range []string{
		"", "plain", "$argon2id$v=19$m=65536,t=3,p=2$onlyfiveparts",
		"$argon2i$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=18$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=4294967295,t=99,p=99$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", // a hostile row is not a memory bomb
		"$argon2id$v=19$m=65536,t=3,p=2$!!!$aGFzaGhhc2hoYXNoaGFzaA",
	} {
		if CheckPassword(enc, "anything") {
			t.Fatalf("%q must never match", enc)
		}
	}
}

func TestPasswordPolicy(t *testing.T) {
	if _, err := HashPassword("short"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("a short password was accepted: %v", err)
	}
	if _, err := HashPassword(strings.Repeat("x", MaxPassword+1)); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("an overlong password was accepted: %v", err)
	}
	if _, err := HashPassword(strings.Repeat(" ", MinPassword)); !errors.Is(err, ErrWeakPassword) {
		t.Fatal("a whitespace-only password was accepted")
	}
}
