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

// WithoutHandCredentials 就地过滤子进程环境中的 Half-Pi 认证凭据和保险箱配置。
func WithoutHandCredentials(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, HandTokenEnv) {
			return true
		}
		name, halfPi := strings.CutPrefix(strings.ToUpper(name), "HALF_PI_")
		if halfPi {
			for component := range strings.SplitSeq(name, "_") {
				switch component {
				case "VAULT", "CREDENTIAL", "CREDENTIALS", "SECRET", "SECRETS", "TOKEN", "PASSWORD", "KEY":
					return true
				}
			}
		}
		return false
	})
}
