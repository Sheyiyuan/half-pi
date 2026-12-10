// Package config 加载 Face 客户端配置并校验长期凭据。
package config

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
)

const (
	// DefaultServerURL 是 Mind Face API 的默认 HTTPS 地址。
	DefaultServerURL = "https://127.0.0.1:15707"
	// ModeHeadless 是机器可消费的 JSONL 客户端模式。
	ModeHeadless = "headless"
	// ModeTUI 是全屏人类终端工作台模式。
	ModeTUI = "tui"
	// ModeReportFollow 以 JSONL 跟随单个会话的持久报告。
	ModeReportFollow = "report-follow"
)

// Config 是 Face 客户端运行时配置。
type Config struct {
	Server ServerConfig `toml:"server"`
	Face   FaceConfig   `toml:"face"`
}

// ServerConfig 是 Mind 连接和凭据信息。
type ServerConfig struct {
	URL       string `toml:"url"`
	Token     string `toml:"token"`
	TLSCAFile string `toml:"tls_ca_file"`

	// ApplicationKey 仅用于读取旧配置。
	ApplicationKey string `toml:"application_key"`
}

// FaceConfig 保存 Face 的运行模式。
type FaceConfig struct {
	Mode string `toml:"mode"`

	// ID 仅用于读取旧配置，Mind 从 token 解析 Face 标签。
	ID string `toml:"id"`
}

// DefaultPath 返回默认 Face 配置路径。
func DefaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "face.toml"
	}
	return filepath.Join(home, ".half-pi", "face", "config.toml")
}

// Load 加载配置，并使用环境变量覆盖连接信息和凭据。
func Load(path string) (*Config, error) {
	if err := secureConfigPath(path, false); err != nil {
		return nil, fmt.Errorf("secure config: %w", err)
	}
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if value := os.Getenv("HALF_PI_FACE_SERVER"); value != "" {
		cfg.Server.URL = value
	}
	if value := os.Getenv("FACE_TOKEN"); value != "" {
		cfg.Server.Token = value
	}
	if value := os.Getenv("HALF_PI_FACE_APPLICATION_KEY"); value != "" {
		cfg.Server.ApplicationKey = value
	}
	if value := os.Getenv("HALF_PI_FACE_TLS_CA_FILE"); value != "" {
		cfg.Server.TLSCAFile = value
	}
	if value := os.Getenv("HALF_PI_FACE_ID"); value != "" {
		cfg.Face.ID = value
	}
	if value := os.Getenv("HALF_PI_FACE_MODE"); value != "" {
		cfg.Face.Mode = value
	}
	if cfg.Server.URL == "" {
		cfg.Server.URL = DefaultServerURL
	}
	if cfg.Face.Mode == "" {
		cfg.Face.Mode = ModeTUI
	}
	return &cfg, nil
}

// Validate 校验 Face token 和当前支持的运行模式。
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("Face config is required")
	}
	if _, err := facehttp.ParseServerURL(c.Server.URL); err != nil {
		return err
	}
	switch c.Face.Mode {
	case ModeTUI, ModeHeadless, ModeReportFollow:
	default:
		return fmt.Errorf("face.mode must be %q, %q or %q", ModeTUI, ModeHeadless, ModeReportFollow)
	}
	token, err := hex.DecodeString(c.Server.Token)
	if err != nil || len(token) != 16 || hex.EncodeToString(token) != c.Server.Token {
		return fmt.Errorf("server.token must be 32 lowercase hex characters")
	}
	return nil
}

// WriteDefault 写入受限权限的默认配置，且不覆盖已有文件。
func WriteDefault(path string) error {
	if err := secureConfigPath(path, true); err != nil {
		return fmt.Errorf("secure config path: %w", err)
	}
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	content := `[server]
url = "` + DefaultServerURL + `"
token = ""
tls_ca_file = ""

[face]
mode = "tui"
`
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(content); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return secureConfigPath(path, false)
}
