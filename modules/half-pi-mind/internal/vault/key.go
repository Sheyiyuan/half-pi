// Package vault 实现 Mind 侧密钥保险箱的主密钥管理、AES-256-GCM 加密与受控解析服务。
package vault

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// MasterKeyEnv 是通过环境变量注入保险箱主密钥的名称。
	MasterKeyEnv = "HALF_PI_VAULT_KEY"
	// MasterKeySize 是 AES-256 主密钥字节长度。
	MasterKeySize = 32
	// DefaultKeyFilename 是 run 目录下默认主密钥文件名。
	DefaultKeyFilename = "vault.key"
)

var errKeyFileExists = errors.New("vault key file already exists")

// DefaultKeyPath 返回给定 run 目录下的默认主密钥文件路径。
func DefaultKeyPath(runDir string) string {
	return filepath.Join(runDir, DefaultKeyFilename)
}

// ZeroBytes 原地清零敏感字节切片。
func ZeroBytes(b []byte) {
	clear(b)
}

// ParseMasterKey 解析 64 字符十六进制或 32 字节 Base64 编码的主密钥。
func ParseMasterKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("vault master key is empty")
	}
	if len(trimmed) == MasterKeySize*2 {
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == MasterKeySize {
			return decoded, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		decoded, err := enc.DecodeString(trimmed)
		if err == nil && len(decoded) == MasterKeySize {
			return decoded, nil
		}
	}
	return nil, fmt.Errorf("vault master key must be 64-char hex or base64 decoding to %d bytes", MasterKeySize)
}

// LoadOrCreateMasterKey 加载保险箱主密钥：优先读取 HALF_PI_VAULT_KEY 环境变量，
// 未设置时读取 keyPath，文件不存在则原子生成 32 字节 0600 密钥文件；
// 环境变量无效或已有密钥文件权限/长度异常时严格 fail closed，绝不覆盖已有文件。
func LoadOrCreateMasterKey(keyPath string) ([]byte, error) {
	if raw, ok := os.LookupEnv(MasterKeyEnv); ok {
		key, err := ParseMasterKey(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid %s: %w", MasterKeyEnv, err)
		}
		return key, nil
	}
	if strings.TrimSpace(keyPath) == "" {
		return nil, fmt.Errorf("vault key path is empty")
	}

	key, exists, err := readExistingKeyFile(keyPath)
	if err != nil {
		return nil, err
	}
	if exists {
		return key, nil
	}

	generated := make([]byte, MasterKeySize)
	if _, err := rand.Read(generated); err != nil {
		return nil, fmt.Errorf("generate vault master key: %w", err)
	}
	if err := writeKeyFileAtomic(keyPath, generated); err != nil {
		ZeroBytes(generated)
		if errors.Is(err, errKeyFileExists) {
			key, exists, readErr := readExistingKeyFile(keyPath)
			if readErr != nil {
				return nil, readErr
			}
			if !exists {
				return nil, fmt.Errorf("vault key file disappeared during creation")
			}
			return key, nil
		}
		return nil, fmt.Errorf("write vault key file: %w", err)
	}
	return generated, nil
}

func readExistingKeyFile(keyPath string) ([]byte, bool, error) {
	info, err := os.Lstat(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("stat vault key file: %w", err)
	}
	if err := validateExistingKeyFile(info); err != nil {
		return nil, false, err
	}
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, false, fmt.Errorf("read vault key file: %w", err)
	}
	if len(data) != MasterKeySize {
		ZeroBytes(data)
		return nil, false, fmt.Errorf("invalid vault key file size: got %d bytes, want %d", len(data), MasterKeySize)
	}
	return data, true, nil
}
