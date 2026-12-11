package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

const (
	// SecretKindEnv 表示将密钥以环境变量注入子进程。
	SecretKindEnv = "env"
	// SecretKindFile 表示将密钥写入 0600 临时文件，并将文件路径通过环境变量传给子进程。
	SecretKindFile = "file"
)

// TransientSecret 描述单次命令执行期间由 Mind 瞬时下发的密钥载荷。
type TransientSecret struct {
	EnvName    string
	SecretName string
	Kind       string
	Value      []byte
}

// ExecSecretRef 描述 exec_command 参数中引用的单个保险箱密钥句柄。
type ExecSecretRef struct {
	EnvName    string
	SecretName string
	Kind       string
}

// ExtractExecSecretRefs 从命令工具参数中提取并校验密钥引用列表；非密钥调用返回 nil, nil。
func ExtractExecSecretRefs(tool string, args json.RawMessage) ([]ExecSecretRef, error) {
	if tool != "exec_command" && tool != "exec_cmd" && tool != "exec_ps" {
		return nil, nil
	}
	var p commandArgs
	if err := json.Unmarshal(args, &p); err != nil {
		return nil, nil
	}
	if len(p.Secrets) == 0 && len(p.SecretFiles) == 0 {
		return nil, nil
	}
	if tool != "exec_command" {
		return nil, fmt.Errorf("tool %q does not support secrets injection", tool)
	}
	if err := validateSecretArgs(p); err != nil {
		return nil, err
	}
	refs := make([]ExecSecretRef, 0, len(p.Secrets)+len(p.SecretFiles))
	for envName, handle := range p.Secrets {
		name, _ := security.ValidateSecretHandle(handle)
		refs = append(refs, ExecSecretRef{EnvName: envName, SecretName: name, Kind: SecretKindEnv})
	}
	for envName, handle := range p.SecretFiles {
		name, _ := security.ValidateSecretHandle(handle)
		refs = append(refs, ExecSecretRef{EnvName: envName, SecretName: name, Kind: SecretKindFile})
	}
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].EnvName < refs[j].EnvName
	})
	return refs, nil
}

type transientSecretsContextKey struct{}

// WithTransientSecrets 将本次命令执行使用的瞬时密钥绑定到上下文。
func WithTransientSecrets(ctx context.Context, secrets []TransientSecret) context.Context {
	return context.WithValue(ctx, transientSecretsContextKey{}, secrets)
}

// TransientSecretsFromContext 返回上下文中绑定的瞬时密钥列表。
func TransientSecretsFromContext(ctx context.Context) []TransientSecret {
	if ctx == nil {
		return nil
	}
	secrets, _ := ctx.Value(transientSecretsContextKey{}).([]TransientSecret)
	return secrets
}

type secretFileRecord struct {
	path string
	size int
}

type preparedExecSecrets struct {
	secrets       []TransientSecret
	envVars       map[string]string
	tempDir       string
	files         []secretFileRecord
	extraReadOnly []string
	redactor      *security.SecretRedactor
	cleanupOnce   sync.Once
}

func prepareExecSecrets(secrets []TransientSecret) (*preparedExecSecrets, error) {
	if len(secrets) == 0 {
		return nil, nil
	}
	p := &preparedExecSecrets{
		secrets: secrets,
		envVars: make(map[string]string, len(secrets)),
	}
	redactionList := make([]security.RedactionSecret, 0, len(secrets))

	fail := func(err error) (*preparedExecSecrets, error) {
		p.Cleanup()
		return nil, err
	}

	for i, s := range secrets {
		if err := security.ValidateSecretEnvName(s.EnvName); err != nil {
			return fail(err)
		}
		if _, dup := p.envVars[s.EnvName]; dup {
			return fail(fmt.Errorf("duplicate secret env name %q", s.EnvName))
		}
		redactionList = append(redactionList, security.RedactionSecret{
			Name:  s.SecretName,
			Value: s.Value,
		})
		switch s.Kind {
		case SecretKindEnv:
			p.envVars[s.EnvName] = string(s.Value)
		case SecretKindFile:
			if p.tempDir == "" {
				dir, err := createSecretTempDir()
				if err != nil {
					return fail(fmt.Errorf("create secret temp dir: %w", err))
				}
				p.tempDir = dir
				p.extraReadOnly = append(p.extraReadOnly, dir)
			}
			filePath := filepath.Join(p.tempDir, fmt.Sprintf("sec-%d", i))
			if err := writeSecretFile(filePath, s.Value); err != nil {
				return fail(fmt.Errorf("write secret file for %q: %w", s.EnvName, err))
			}
			p.files = append(p.files, secretFileRecord{path: filePath, size: len(s.Value)})
			p.envVars[s.EnvName] = filePath
		default:
			return fail(fmt.Errorf("unsupported transient secret kind %q", s.Kind))
		}
	}

	p.redactor = security.NewSecretRedactor(redactionList)
	return p, nil
}

func writeSecretFile(path string, value []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(value); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (p *preparedExecSecrets) applyEnv(cmd *exec.Cmd) {
	if p == nil || len(p.envVars) == 0 {
		return
	}
	env := security.WithoutHandCredentials(cmd.Environ())
	filtered := make([]string, 0, len(env)+len(p.envVars))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, override := p.envVars[key]; override {
			continue
		}
		filtered = append(filtered, entry)
	}
	for k, v := range p.envVars {
		filtered = append(filtered, k+"="+v)
	}
	cmd.Env = filtered
}

func (p *preparedExecSecrets) Cleanup() {
	if p == nil {
		return
	}
	p.cleanupOnce.Do(func() {
		for _, rec := range p.files {
			overwriteFileWithZeros(rec.path, rec.size)
		}
		if p.tempDir != "" {
			_ = os.RemoveAll(p.tempDir)
		}
		for i := range p.secrets {
			security.ZeroBytes(p.secrets[i].Value)
		}
	})
}

func overwriteFileWithZeros(path string, size int) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	if size <= 0 {
		if info, statErr := f.Stat(); statErr == nil && info.Size() > 0 {
			size = int(info.Size())
		}
	}
	if size > 0 {
		zeros := make([]byte, min(size, 4096))
		remaining := size
		for remaining > 0 {
			n := min(remaining, len(zeros))
			if _, err := f.Write(zeros[:n]); err != nil {
				break
			}
			remaining -= n
		}
	}
	_ = f.Sync()
}
