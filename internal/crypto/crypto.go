package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/scrypt"
)

const (
	encStreamMagic   = "DVENC1\x00"
	encStreamSaltLen = 16
	encChunkSize     = 64 * 1024
)

// Claims represents the JWT payload for an authenticated admin user.
type Claims struct {
	UserID   uint   `json:"user_id"`
	Username string `json:"username"`
	jwt.RegisteredClaims
}

// HashPassword hashes a plaintext password with bcrypt.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// CheckPassword verifies a plaintext password against a bcrypt hash.
func CheckPassword(password, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// GenerateJWT issues a signed HS256 JWT token valid for 24 hours.
func GenerateJWT(secret []byte, userID uint, username string) (string, error) {
	now := time.Now()
	claims := Claims{
		UserID:   userID,
		Username: username,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(24 * time.Hour)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(secret)
}

// ParseJWT validates and extracts Claims from a JWT token string.
func ParseJWT(secret []byte, tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return secret, nil
	})
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, errors.New("invalid token")
	}
	return claims, nil
}

// GenerateTOTPSecret generates a new TOTP secret and otpauth URL for authenticator apps.
func GenerateTOTPSecret(issuer, account string) (secret, otpauthURL string, err error) {
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      issuer,
		AccountName: account,
	})
	if err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

// VerifyTOTP validates a 6-digit TOTP code against a base32 secret.
func VerifyTOTP(secret, code string) bool {
	return totp.Validate(code, secret)
}

// EncryptString encrypts sensitive config strings at rest with AES-256-GCM.
func EncryptString(masterKey []byte, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptString decrypts strings previously encrypted by EncryptString.
func DecryptString(masterKey []byte, encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	nonce, cipherBytes := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, cipherBytes, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// EncryptFile encrypts srcPath into dstPath using chunked AES-256-GCM and a scrypt-derived key.
func EncryptFile(srcPath, dstPath, passphrase string) error {
	if passphrase == "" {
		return errors.New("passphrase cannot be empty")
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer dst.Close()

	salt := make([]byte, encStreamSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	key, err := scrypt.Key([]byte(passphrase), salt, 32768, 8, 1, 32)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	if _, err := dst.Write([]byte(encStreamMagic)); err != nil {
		return err
	}
	if _, err := dst.Write(salt); err != nil {
		return err
	}

	buf := make([]byte, encChunkSize)
	nonce := make([]byte, gcm.NonceSize())
	var seq uint64
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
				return err
			}
			var aad [8]byte
			binary.BigEndian.PutUint64(aad[:], seq)
			seq++
			sealed := gcm.Seal(nil, nonce, buf[:n], aad[:])
			var lenBuf [4]byte
			binary.BigEndian.PutUint32(lenBuf[:], uint32(len(sealed)))
			if _, err := dst.Write(nonce); err != nil {
				return err
			}
			if _, err := dst.Write(lenBuf[:]); err != nil {
				return err
			}
			if _, err := dst.Write(sealed); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	return nil
}

// DecryptFile decrypts a file encrypted by EncryptFile.
func DecryptFile(srcPath, dstPath, passphrase string) error {
	if passphrase == "" {
		return errors.New("passphrase cannot be empty")
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	magic := make([]byte, len(encStreamMagic))
	if _, err := io.ReadFull(src, magic); err != nil {
		return fmt.Errorf("read header: %w", err)
	}
	if string(magic) != encStreamMagic {
		return errors.New("invalid encrypted archive header")
	}

	salt := make([]byte, encStreamSaltLen)
	if _, err := io.ReadFull(src, salt); err != nil {
		return err
	}
	key, err := scrypt.Key([]byte(passphrase), salt, 32768, 8, 1, 32)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	dst, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer dst.Close()

	nonce := make([]byte, gcm.NonceSize())
	var lenBuf [4]byte
	var seq uint64
	for {
		_, err := io.ReadFull(src, nonce)
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read nonce: %w", err)
		}
		if _, err := io.ReadFull(src, lenBuf[:]); err != nil {
			return fmt.Errorf("read chunk length: %w", err)
		}
		chunkLen := binary.BigEndian.Uint32(lenBuf[:])
		if chunkLen == 0 || chunkLen > encChunkSize+1024 {
			return errors.New("corrupted encrypted chunk size")
		}
		sealed := make([]byte, chunkLen)
		if _, err := io.ReadFull(src, sealed); err != nil {
			return fmt.Errorf("read chunk payload: %w", err)
		}
		var aad [8]byte
		binary.BigEndian.PutUint64(aad[:], seq)
		seq++
		plain, err := gcm.Open(nil, nonce, sealed, aad[:])
		if err != nil {
			return errors.New("decryption failed: wrong passphrase or corrupted file")
		}
		if _, err := dst.Write(plain); err != nil {
			return err
		}
	}
	return nil
}

// IsEncryptedArchive checks whether a file starts with the DockVault encryption magic bytes.
func IsEncryptedArchive(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(encStreamMagic))
	n, err := io.ReadFull(f, buf)
	return err == nil && n == len(encStreamMagic) && string(buf) == encStreamMagic
}

// SHA256File computes the hex-encoded SHA-256 checksum of a file.
func SHA256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}
