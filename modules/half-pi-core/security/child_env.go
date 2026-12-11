package security

import (
	"slices"
	"strings"
)

const (
	// HandTokenEnv 是 Hand 读取连接令牌的环境变量。
	HandTokenEnv = "HAND_TOKEN"
	// HandApplicationKeyEnv 是 Hand 读取应用层密钥的环境变量。
	HandApplicationKeyEnv = "HALF_PI_HAND_APPLICATION_KEY"
)

// WithoutHandCredentials 就地过滤子进程环境中的 Hand 认证凭据。
func WithoutHandCredentials(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, HandTokenEnv) || strings.EqualFold(name, HandApplicationKeyEnv)
	})
}
