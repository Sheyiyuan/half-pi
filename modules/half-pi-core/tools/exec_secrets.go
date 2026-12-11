package tools

import (
	"bytes"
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
	// MaxExecSecretMappings 限制单次命令的密钥映射数量。
	MaxExecSecretMappings = 16
	// MaxExecSecretBytes 限制单次命令所有密钥映射的明文总字节数。
	MaxExecSecretBytes = 1 << 20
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
		return nil, fmt.Errorf("decode command secret references: %w", err)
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
	return execSecretRefs(p), nil
}

func execSecretRefs(p commandArgs) []ExecSecretRef {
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
	return refs
}

type transientSecretsContextKey struct{}

type transientSecretPayload struct {
	mu      sync.Mutex
	secrets []TransientSecret
}

// WithTransientSecrets 将密钥明文的所有权交给一次性命令上下文。
func WithTransientSecrets(ctx context.Context, secrets []TransientSecret) context.Context {
	if len(secrets) == 0 {
		return ctx
	}
	return context.WithValue(ctx, transientSecretsContextKey{}, &transientSecretPayload{secrets: secrets})
}

func takeTransientSecrets(ctx context.Context) []TransientSecret {
	p, _ := ctx.Value(transientSecretsContextKey{}).(*transientSecretPayload)
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	secrets := p.secrets
	p.secrets = nil
	return secrets
}

// ClearTransientSecrets 清零尚未被命令接管的明文，包括执行前被拒绝或取消的调用。
func ClearTransientSecrets(ctx context.Context) {
	zeroTransientSecrets(takeTransientSecrets(ctx))
}

func zeroTransientSecrets(secrets []TransientSecret) {
	for i := range secrets {
		security.ZeroBytes(secrets[i].Value)
		secrets[i].Value = nil
	}
}

// ValidateExecTransientSecrets 校验命令的密钥引用与收到的明文载荷逐项一致。
func ValidateExecTransientSecrets(tool string, args json.RawMessage, secrets []TransientSecret) error {
	refs, err := ExtractExecSecretRefs(tool, args)
	if err != nil {
		return err
	}
	if len(secrets) > 0 && tool != "exec_command" {
		return fmt.Errorf("transient secrets are only supported on exec_command")
	}
	return validateTransientSecrets(refs, secrets)
}

func validateTransientSecrets(refs []ExecSecretRef, secrets []TransientSecret) error {
	if len(refs) != len(secrets) {
		return fmt.Errorf("approved secret references and transient secret payloads must match one-to-one")
	}
	if len(refs) == 0 {
		return nil
	}
	approved := make(map[string]ExecSecretRef, len(refs))
	for _, ref := range refs {
		key := execEnvNameKey(ref.EnvName)
		if _, exists := approved[key]; exists {
			return fmt.Errorf("duplicate secret env name %q", ref.EnvName)
		}
		approved[key] = ref
	}
	total := 0
	for _, secret := range secrets {
		key := execEnvNameKey(secret.EnvName)
		want := ExecSecretRef{EnvName: secret.EnvName, SecretName: secret.SecretName, Kind: secret.Kind}
		if ref, exists := approved[key]; !exists || ref != want {
			return fmt.Errorf("transient secret payload does not match an approved reference")
		}
		delete(approved, key)
		if len(secret.Value) < security.MinRedactionSecretBytes || len(secret.Value) > MaxExecSecretBytes-total {
			return fmt.Errorf("transient secret payload size is outside allowed limits")
		}
		total += len(secret.Value)
		if secret.Kind == SecretKindEnv && bytes.IndexByte(secret.Value, 0) >= 0 {
			return fmt.Errorf("transient environment secret contains a NUL byte")
		}
	}
	return nil
}

type secretFileRecord struct {
	name string
	file *os.File
	info os.FileInfo
	size int
}

type preparedExecSecrets struct {
	envVars       map[string]string
	tempDir       string
	dirInfo       os.FileInfo
	root          *os.Root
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
		envVars: make(map[string]string, len(secrets)),
	}
	redactionList := make([]security.RedactionSecret, 0, len(secrets))

	fail := func(err error) (*preparedExecSecrets, error) {
		p.Cleanup()
		return nil, err
	}

	for i, s := range secrets {
		redactionList = append(redactionList, security.RedactionSecret{
			Name:  s.SecretName,
			Value: s.Value,
		})
		key := execEnvNameKey(s.EnvName)
		switch s.Kind {
		case SecretKindEnv:
			p.envVars[key] = s.EnvName + "=" + string(s.Value)
		case SecretKindFile:
			if p.tempDir == "" {
				if err := p.openTempDir(); err != nil {
					return fail(fmt.Errorf("create secret temp dir: %w", err))
				}
			}
			name := fmt.Sprintf("sec-%d", i)
			if err := p.writeSecretFile(name, s.Value); err != nil {
				return fail(fmt.Errorf("write secret file for %q: %w", s.EnvName, err))
			}
			p.envVars[key] = s.EnvName + "=" + filepath.Join(p.tempDir, name)
		default:
			return fail(fmt.Errorf("unsupported transient secret kind %q", s.Kind))
		}
	}

	p.redactor = security.NewSecretRedactor(redactionList)
	return p, nil
}

func (p *preparedExecSecrets) openTempDir() (retErr error) {
	dir, err := createSecretTempDir()
	if err != nil {
		return err
	}
	dir = filepath.Join(canonicalFilePath(filepath.Dir(dir)), filepath.Base(dir))
	before, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !before.IsDir() {
		return fmt.Errorf("secret temp path is no longer a directory")
	}
	defer func() {
		if retErr != nil {
			if current, err := os.Lstat(dir); err == nil && os.SameFile(before, current) {
				_ = os.Remove(dir)
			}
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	info, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return err
	}
	if !os.SameFile(before, info) {
		_ = root.Close()
		return fmt.Errorf("secret temp directory changed while opening")
	}
	registerExecSecretDir(dir, info)
	p.tempDir, p.root, p.dirInfo = dir, root, info
	p.extraReadOnly = append(p.extraReadOnly, dir)
	return nil
}

func (p *preparedExecSecrets) writeSecretFile(name string, value []byte) error {
	file, info, err := openExecSecretFile(p.root, name)
	if err != nil {
		return err
	}
	p.files = append(p.files, secretFileRecord{name: name, file: file, info: info, size: len(value)})
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	_, err = file.Write(value)
	return err
}

func (p *preparedExecSecrets) applyEnv(cmd *exec.Cmd) {
	if p == nil || len(p.envVars) == 0 {
		return
	}
	env := cmd.Environ()
	filtered := make([]string, 0, len(env)+len(p.envVars))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, override := p.envVars[execEnvNameKey(key)]; override {
			continue
		}
		filtered = append(filtered, entry)
	}
	for _, v := range p.envVars {
		filtered = append(filtered, v)
	}
	cmd.Env = filtered
}

func (p *preparedExecSecrets) Cleanup() {
	if p == nil {
		return
	}
	p.cleanupOnce.Do(func() {
		for _, rec := range p.files {
			overwriteFileWithZeros(rec.file, rec.size)
			_ = rec.file.Close()
			if current, err := p.root.Lstat(rec.name); err == nil && os.SameFile(rec.info, current) {
				_ = p.root.Remove(rec.name)
			}
			unregisterExecSecretFile(rec.file)
		}
		if p.root != nil {
			_ = p.root.Close()
			if current, err := os.Lstat(p.tempDir); err == nil && os.SameFile(p.dirInfo, current) {
				_ = os.Remove(p.tempDir)
			}
			unregisterExecSecretDir(p.tempDir)
		}
	})
}

func overwriteFileWithZeros(file *os.File, size int) {
	var zeros [4096]byte
	for offset := 0; offset < size; {
		n := min(size-offset, len(zeros))
		if _, err := file.WriteAt(zeros[:n], int64(offset)); err != nil {
			break
		}
		offset += n
	}
	_ = file.Sync()
}
