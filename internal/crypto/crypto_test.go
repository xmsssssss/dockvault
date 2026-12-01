package crypto

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPasswordAndJWT(t *testing.T) {
	hash, err := HashPassword("SuperSecret123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !CheckPassword("SuperSecret123", hash) {
		t.Fatal("expected password check to pass")
	}
	if CheckPassword("wrong", hash) {
		t.Fatal("expected wrong password to fail")
	}

	key := []byte("01234567890123456789012345678901")
	tok, err := GenerateJWT(key, 42, "admin")
	if err != nil {
		t.Fatalf("GenerateJWT: %v", err)
	}
	claims, err := ParseJWT(key, tok)
	if err != nil {
		t.Fatalf("ParseJWT: %v", err)
	}
	if claims.UserID != 42 || claims.Username != "admin" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}

func TestStringAndFileEncryption(t *testing.T) {
	key := []byte("01234567890123456789012345678901")
	enc, err := EncryptString(key, "openlist-pass-!@#")
	if err != nil {
		t.Fatalf("EncryptString: %v", err)
	}
	dec, err := DecryptString(key, enc)
	if err != nil || dec != "openlist-pass-!@#" {
		t.Fatalf("DecryptString mismatch: %q, err=%v", dec, err)
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "plain.bin")
	encFile := filepath.Join(dir, "plain.bin.enc")
	decFile := filepath.Join(dir, "plain.bin.dec")

	payload := make([]byte, 200*1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := EncryptFile(src, encFile, "archive-pass"); err != nil {
		t.Fatalf("EncryptFile: %v", err)
	}
	if !IsEncryptedArchive(encFile) {
		t.Fatal("expected IsEncryptedArchive to return true")
	}
	if err := DecryptFile(encFile, decFile, "wrong-pass"); err == nil {
		t.Fatal("expected DecryptFile to fail with wrong passphrase")
	}
	if err := DecryptFile(encFile, decFile, "archive-pass"); err != nil {
		t.Fatalf("DecryptFile: %v", err)
	}
	got, err := os.ReadFile(decFile)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("decrypted file content mismatch")
	}
}
