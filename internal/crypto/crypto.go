package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"linkdeck/internal/domain"
)

// Box provides AES-256-GCM encryption at rest and keyed HMAC fingerprinting.
type Box struct {
	key []byte
	gcm cipher.AEAD
}

// LoadOrCreate initializes the master key from envHex or a separate key file (0600 perms).
func LoadOrCreate(envKey, keyPath string) (*Box, error) {
	var raw []byte
	if strings.TrimSpace(envKey) != "" {
		var err error
		raw, err = decodeKey(strings.TrimSpace(envKey))
		if err != nil {
			return nil, fmt.Errorf("invalid master key: %w", err)
		}
	} else {
		if data, err := os.ReadFile(keyPath); err == nil {
			raw, err = decodeKey(strings.TrimSpace(string(data)))
			if err != nil {
				return nil, fmt.Errorf("corrupt key file %s: %w", keyPath, err)
			}
		} else if os.IsNotExist(err) {
			raw = make([]byte, 32)
			if _, err := io.ReadFull(rand.Reader, raw); err != nil {
				return nil, fmt.Errorf("generate master key: %w", err)
			}
			if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
				return nil, fmt.Errorf("create key dir: %w", err)
			}
			encoded := hex.EncodeToString(raw) + "\n"
			if err := os.WriteFile(keyPath, []byte(encoded), 0o600); err != nil {
				return nil, fmt.Errorf("write master key file: %w", err)
			}
		} else {
			return nil, fmt.Errorf("read key file: %w", err)
		}
	}
	return NewBox(raw)
}

// NewBox creates a Box from a 32-byte key.
func NewBox(key []byte) (*Box, error) {
	if len(key) != 32 {
		sum := sha256.Sum256(key)
		key = sum[:]
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	cp := make([]byte, len(key))
	copy(cp, key)
	return &Box{key: cp, gcm: gcm}, nil
}

func decodeKey(s string) ([]byte, error) {
	if b, err := hex.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if len(s) >= 16 {
		sum := sha256.Sum256([]byte(s))
		return sum[:], nil
	}
	return nil, fmt.Errorf("key must be 32-byte hex/base64 or >=16 char passphrase")
}

// EncryptString encrypts plaintext with AES-256-GCM and encodes as base64.
func (b *Box) EncryptString(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, b.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := b.gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ct), nil
}

// DecryptString decrypts a base64 AES-256-GCM ciphertext.
func (b *Box) DecryptString(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("decode ciphertext: %w", err)
	}
	ns := b.gcm.NonceSize()
	if len(raw) < ns {
		return "", fmt.Errorf("ciphertext too short")
	}
	pt, err := b.gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("decrypt ciphertext: %w", err)
	}
	return string(pt), nil
}

// EncryptJSON marshals v and encrypts it.
func (b *Box) EncryptJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return b.EncryptString(string(raw))
}

// DecryptJSON decrypts and unmarshals into dst.
func (b *Box) DecryptJSON(encoded string, dst any) error {
	pt, err := b.DecryptString(encoded)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(pt), dst)
}

// NodeFingerprint computes a keyed HMAC-SHA256 fingerprint over protocol, address,
// port, credential digest, and routing-affecting transport/TLS parameters.
// Display name is intentionally excluded so renames preserve probe history,
// while credential/port/transport changes produce a distinct fingerprint or revision.
func (b *Box) NodeFingerprint(p domain.NodeParams) string {
	alpn := append([]string(nil), p.ALPN...)
	sort.Strings(alpn)

	pluginKeys := make([]string, 0, len(p.PluginOpts))
	for k := range p.PluginOpts {
		pluginKeys = append(pluginKeys, k)
	}
	sort.Strings(pluginKeys)
	var pluginParts []string
	for _, k := range pluginKeys {
		pluginParts = append(pluginParts, k+"="+p.PluginOpts[k])
	}

	canonical := strings.Join([]string{
		string(p.Protocol),
		strings.ToLower(strings.TrimSpace(p.Server)),
		fmt.Sprintf("%d", p.Port),
		p.Password,
		p.UUID,
		strings.ToLower(p.Method),
		fmt.Sprintf("%d", p.AlterID),
		p.Flow,
		strings.ToLower(p.Network),
		fmt.Sprintf("%t", p.TLS),
		strings.ToLower(p.SNI),
		strings.Join(alpn, ","),
		p.Fingerprint,
		fmt.Sprintf("%t", p.SkipCert),
		p.WSPath,
		strings.ToLower(p.WSHost),
		p.GRPCService,
		p.RealityPK,
		p.RealitySID,
		p.Obfs,
		p.ObfsPass,
		p.Plugin,
		strings.Join(pluginParts, ";"),
	}, "\x00")

	mac := hmac.New(sha256.New, b.key)
	mac.Write([]byte("node-fp-v1\x00"))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// RouteKey computes a keyed HMAC for the stable route endpoint (protocol+server+port)
// so we can detect in-place credential/transport rotation vs brand-new routes if needed.
func (b *Box) RouteKey(p domain.NodeParams) string {
	mac := hmac.New(sha256.New, b.key)
	mac.Write([]byte("route-key-v1\x00"))
	mac.Write([]byte(fmt.Sprintf("%s\x00%s\x00%d", p.Protocol, strings.ToLower(strings.TrimSpace(p.Server)), p.Port)))
	return hex.EncodeToString(mac.Sum(nil))[:24]
}

// GenerateToken produces a high-entropy URL-safe token with ld_ prefix.
func GenerateToken() (plain, prefix, hash string, err error) {
	buf := make([]byte, 24)
	if _, err = io.ReadFull(rand.Reader, buf); err != nil {
		return "", "", "", err
	}
	plain = "ld_" + base64.RawURLEncoding.EncodeToString(buf)
	prefix = plain[:11] + "..."
	hash = SHA256Hex(plain)
	return plain, prefix, hash, nil
}

// SHA256Hex returns the hex-encoded SHA-256 digest of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SignSession creates an HMAC signature for a session payload.
func (b *Box) SignSession(payload string) string {
	mac := hmac.New(sha256.New, b.key)
	mac.Write([]byte("session-v1\x00"))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifySession validates an HMAC signature in constant time.
func (b *Box) VerifySession(payload, sig string) bool {
	expected := b.SignSession(payload)
	return hmac.Equal([]byte(expected), []byte(sig))
}
