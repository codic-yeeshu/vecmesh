package cloud

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"github.com/klauspost/compress/zstd"

	"github.com/codic-yeeshu/vecmesh/internal/config"
)

const (
	MaxSnapshotPlainBytes = 256 * 1024 * 1024 // 256 MiB decompression bomb guard
	MaxCuratedPlainBytes  = 16 * 1024 * 1024  // 16 MiB curated JSONL guard
)

// LoadOrCreateIdentity loads ~/.vecmesh/keys/identity.age (or creates an X25519 keypair with 0600 perms).
// The identity key NEVER leaves the local machine (ADR-010, CONVENTIONS.md §3).
func LoadOrCreateIdentity(home string) (*age.X25519Identity, error) {
	keyPath := config.IdentityKeyPath(home)
	data, err := os.ReadFile(keyPath)
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			id, parseErr := age.ParseX25519Identity(line)
			if parseErr != nil {
				return nil, fmt.Errorf("parse %s: %w", keyPath, parseErr)
			}
			return id, nil
		}
		return nil, fmt.Errorf("no age identity found in %s", keyPath)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", keyPath, err)
	}

	id, err := age.GenerateX25519Identity()
	if err != nil {
		return nil, fmt.Errorf("generate age identity: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, fmt.Errorf("create keys dir: %w", err)
	}
	content := fmt.Sprintf("# VecMesh local age encryption key — NEVER commit or upload this file.\n# public key: %s\n%s\n",
		id.Recipient().String(), id.String())
	if err := os.WriteFile(keyPath, []byte(content), 0o600); err != nil {
		return nil, fmt.Errorf("write %s: %w", keyPath, err)
	}
	return id, nil
}

// CompressAndEncrypt compresses plain with zstd and encrypts with age (ADR-010).
func CompressAndEncrypt(plain []byte, recipient age.Recipient) ([]byte, error) {
	var zbuf bytes.Buffer
	zw, err := zstd.NewWriter(&zbuf, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		return nil, fmt.Errorf("create zstd writer: %w", err)
	}
	if _, err := zw.Write(plain); err != nil {
		zw.Close()
		return nil, fmt.Errorf("zstd compress: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("zstd close: %w", err)
	}
	return EncryptBytes(zbuf.Bytes(), recipient)
}

// DecryptAndDecompress decrypts age ciphertext and decompresses zstd with a hard maxPlainBytes bound.
func DecryptAndDecompress(ciphertext []byte, identity age.Identity, maxPlainBytes int64) ([]byte, error) {
	if maxPlainBytes <= 0 {
		maxPlainBytes = MaxSnapshotPlainBytes
	}
	r, err := age.Decrypt(bytes.NewReader(ciphertext), identity)
	if err != nil {
		return nil, fmt.Errorf("age decrypt: %w", err)
	}
	zr, err := zstd.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("create zstd reader: %w", err)
	}
	defer zr.Close()

	out, err := io.ReadAll(io.LimitReader(zr, maxPlainBytes+1))
	if err != nil {
		return nil, fmt.Errorf("zstd decompress: %w", err)
	}
	if int64(len(out)) > maxPlainBytes {
		return nil, fmt.Errorf("decompressed snapshot exceeds %d byte safety cap", maxPlainBytes)
	}
	return out, nil
}

// EncryptBytes encrypts data using age without extra compression (used for curated/*.jsonl.age).
func EncryptBytes(plain []byte, recipient age.Recipient) ([]byte, error) {
	var out bytes.Buffer
	w, err := age.Encrypt(&out, recipient)
	if err != nil {
		return nil, fmt.Errorf("age encrypt init: %w", err)
	}
	if _, err := w.Write(plain); err != nil {
		return nil, fmt.Errorf("age encrypt write: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("age encrypt close: %w", err)
	}
	return out.Bytes(), nil
}

// DecryptBytes decrypts age ciphertext with a hard plaintext size cap.
func DecryptBytes(ciphertext []byte, identity age.Identity, maxPlainBytes int64) ([]byte, error) {
	if maxPlainBytes <= 0 {
		maxPlainBytes = MaxCuratedPlainBytes
	}
	r, err := age.Decrypt(bytes.NewReader(ciphertext), identity)
	if err != nil {
		return nil, fmt.Errorf("age decrypt: %w", err)
	}
	out, err := io.ReadAll(io.LimitReader(r, maxPlainBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read decrypted payload: %w", err)
	}
	if int64(len(out)) > maxPlainBytes {
		return nil, fmt.Errorf("decrypted payload exceeds %d byte safety cap", maxPlainBytes)
	}
	return out, nil
}

func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
