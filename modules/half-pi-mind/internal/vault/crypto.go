package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
)

const (
	// NonceSize 是 AES-256-GCM 随机 Nonce 字节长度。
	NonceSize = 12
	// VerifySaltSize 是核验哈希独立随机盐字节长度。
	VerifySaltSize = 16
	// VerifyHashSize 是核验哈希输出字节长度。
	VerifyHashSize = 32
	// VerifyIterations 是 PBKDF2-HMAC-SHA256 迭代次数。
	VerifyIterations = 210_000
)

// BuildAAD 构造绑定密钥标识、句柄名与版本的 AES-GCM 附加认证数据。
func BuildAAD(id, name string, version int64) []byte {
	return []byte(fmt.Sprintf("half-pi-vault:v1:%s:%s:%d", id, name, version))
}

// Encrypt 使用 AES-256-GCM 与随机 12 字节 Nonce 加密明文，并绑定 AAD。
func Encrypt(key, plaintext []byte, id, name string, version int64) (ciphertext, nonce []byte, err error) {
	if len(key) != MasterKeySize {
		return nil, nil, fmt.Errorf("invalid master key size: %d", len(key))
	}
	if id == "" || name == "" || version < 1 {
		return nil, nil, fmt.Errorf("invalid AAD parameters")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("create AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("create GCM: %w", err)
	}
	nonce = make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("generate nonce: %w", err)
	}
	aad := BuildAAD(id, name, version)
	ciphertext = gcm.Seal(nil, nonce, plaintext, aad)
	return ciphertext, nonce, nil
}

// Decrypt 使用 AES-256-GCM 解密密文并验证 AAD；密文篡改或 AAD 不匹配时失败关闭。
func Decrypt(key, ciphertext, nonce []byte, id, name string, version int64) ([]byte, error) {
	if len(key) != MasterKeySize {
		return nil, fmt.Errorf("invalid master key size: %d", len(key))
	}
	if len(nonce) != NonceSize {
		return nil, fmt.Errorf("invalid nonce size: %d", len(nonce))
	}
	if id == "" || name == "" || version < 1 {
		return nil, fmt.Errorf("invalid AAD parameters")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}
	aad := BuildAAD(id, name, version)
	plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("decrypt secret failed: %w", err)
	}
	return plaintext, nil
}

// HashForVerify 为明文生成独立 16 字节随机盐与 PBKDF2-HMAC-SHA256 核验哈希。
func HashForVerify(plaintext []byte) (salt, hash []byte, err error) {
	salt = make([]byte, VerifySaltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, fmt.Errorf("generate verify salt: %w", err)
	}
	hash, err = pbkdf2.Key(sha256.New, string(plaintext), salt, VerifyIterations, VerifyHashSize)
	if err != nil {
		return nil, nil, fmt.Errorf("derive verify hash: %w", err)
	}
	return salt, hash, nil
}

// VerifySecret 在不解密密文的前提下以恒定时间比对候选值与核验哈希。
func VerifySecret(plaintext, salt, hash []byte) bool {
	if len(salt) != VerifySaltSize || len(hash) != VerifyHashSize {
		return false
	}
	derived, err := pbkdf2.Key(sha256.New, string(plaintext), salt, VerifyIterations, VerifyHashSize)
	if err != nil {
		return false
	}
	defer ZeroBytes(derived)
	return subtle.ConstantTimeCompare(derived, hash) == 1
}
