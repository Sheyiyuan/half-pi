// Package artifact 管理 Mind 的会话产物、传输票据和磁盘回收。
package artifact

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const (
	// DefaultMaxFileBytes 是默认单个产物大小上限。
	DefaultMaxFileBytes int64 = 50 << 20
	// DefaultMaxConversationBytes 是默认会话磁盘配额。
	DefaultMaxConversationBytes int64 = 500 << 20
	// DefaultMaxTotalBytes 是默认产物总磁盘配额。
	DefaultMaxTotalBytes int64 = 5 << 30
	// MaxConfigurableFileBytes 是产物配置允许设置的单文件硬上限。
	MaxConfigurableFileBytes int64 = 256 << 20
	// DefaultTTL 是默认产物保留时间。
	DefaultTTL = 7 * 24 * time.Hour
	// LocalPrincipalID 是 Mind REPL 创建产物时使用的本地主体。
	LocalPrincipalID = "local:repl"

	defaultGCInterval = time.Minute
	cleanupTimeout    = 5 * time.Second
	tempDir           = ".tmp"
)

var (
	// ErrNotFound 表示产物未知或上传尚未成功。
	ErrNotFound = errors.New("artifact not found")
	// ErrGone 表示产物已删除或过期。
	ErrGone = errors.New("artifact is no longer available")
	// ErrInvalid 表示产物操作参数无效。
	ErrInvalid = errors.New("invalid artifact request")
	// ErrQuotaExceeded 表示 Face 上传超过单文件、会话或总配额。
	ErrQuotaExceeded = errors.New("artifact storage quota exceeded")
)

// Options 配置产物配额、保留期和回收周期。零值采用默认设置，负的 GCInterval 禁用周期回收。
type Options struct {
	MaxFileBytes         int64
	MaxConversationBytes int64
	MaxTotalBytes        int64
	TTL                  time.Duration
	GCInterval           time.Duration
	OnReady              func(protocol.ArtifactRef)
	OnGCError            func(error)
}

// Service 管理同一 Mind 状态目录下的产物。调用者在关闭 SQLite 前须关闭 Service。
type Service struct {
	store     *store.Store
	root      *os.Root
	opts      Options
	ctx       context.Context
	cancel    context.CancelFunc
	workers   sync.WaitGroup
	closeOnce sync.Once

	// mu 串行化票据消费和磁盘配额预留，并防止关机期间接纳新的上传。
	mu              sync.Mutex
	tickets         map[string]grant
	active          map[string]*upload
	downloadTickets map[string]downloadGrant
	activeDownloads map[string]context.CancelFunc

	readersMu sync.Mutex
	readers   map[string]int
}

// New 打开私有存储目录，恢复中断的上传后启动回收后台任务。
func New(ctx context.Context, db *store.Store, dir string, opts Options) (*Service, error) {
	if opts.MaxFileBytes == 0 {
		opts.MaxFileBytes = DefaultMaxFileBytes
	}
	if opts.MaxConversationBytes == 0 {
		opts.MaxConversationBytes = DefaultMaxConversationBytes
	}
	if opts.MaxTotalBytes == 0 {
		opts.MaxTotalBytes = DefaultMaxTotalBytes
	}
	if opts.TTL == 0 {
		opts.TTL = DefaultTTL
	}
	if opts.GCInterval == 0 {
		opts.GCInterval = defaultGCInterval
	}
	if db == nil || opts.MaxFileBytes < 1 || opts.MaxFileBytes > MaxConfigurableFileBytes ||
		opts.MaxConversationBytes < 1 || opts.MaxTotalBytes < 1 || opts.TTL < 0 {
		return nil, ErrInvalid
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create artifact directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("inspect artifact directory: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("artifact path is not a directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, fmt.Errorf("secure artifact directory: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open artifact directory: %w", err)
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &Service{store: db, root: root, opts: opts, ctx: lifetime, cancel: cancel,
		tickets: make(map[string]grant), active: make(map[string]*upload), readers: make(map[string]int),
		downloadTickets: make(map[string]downloadGrant), activeDownloads: make(map[string]context.CancelFunc)}
	if err := s.recover(ctx); err != nil {
		cancel()
		root.Close()
		return nil, fmt.Errorf("recover artifact storage: %w", err)
	}
	if opts.GCInterval > 0 {
		s.workers.Go(s.runGC)
	}
	return s, nil
}

// Close 停止回收任务、取消活跃上传并关闭存储目录句柄。
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.cancel()
		s.mu.Unlock()
		s.workers.Wait()
		for _, a := range s.takeExpiredTickets(time.Now()) {
			s.reportCleanupError(s.failUpload(a))
		}
		s.reportCleanupError(s.root.Close())
	})
}

// MaxFileBytes 返回 Mind 当前配置的单文件限制。
func (s *Service) MaxFileBytes() int64 {
	return s.opts.MaxFileBytes
}

// Get 读取已经提交的产物状态，并在 GC 尚未运行时实时判断过期。
func (s *Service) Get(ctx context.Context, id string) (store.ArtifactRecord, error) {
	if !validStorageID(id) {
		return store.ArtifactRecord{}, ErrNotFound
	}
	a, err := s.store.GetArtifact(ctx, id)
	return availableArtifact(a, err)
}

func availableArtifact(a store.ArtifactRecord, err error) (store.ArtifactRecord, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return store.ArtifactRecord{}, ErrNotFound
	}
	if err != nil {
		return store.ArtifactRecord{}, err
	}
	switch a.Status {
	case protocol.ArtifactReady:
		if !a.ExpiresAt.After(time.Now()) {
			a.Status = protocol.ArtifactExpired
		}
	case protocol.ArtifactExpired, protocol.ArtifactDeleted:
	default:
		return store.ArtifactRecord{}, ErrNotFound
	}
	return a, nil
}

// GetForConversation 验证产物当前可用且属于指定会话和主体。
func (s *Service) GetForConversation(ctx context.Context, conversationID, principalID, id string) (store.ArtifactRecord, error) {
	if conversationID == "" || principalID == "" || !validStorageID(id) {
		return store.ArtifactRecord{}, ErrNotFound
	}
	a, err := s.store.GetArtifactForConversation(ctx, id, conversationID, principalID)
	a, err = availableArtifact(a, err)
	if err == nil && a.Status != protocol.ArtifactReady {
		return store.ArtifactRecord{}, ErrGone
	}
	return a, err
}

// List 读取该会话和主体可下载的产物。
func (s *Service) List(ctx context.Context, conversationID, principalID, cursor string, limit int) (protocol.FaceArtifactListResult, error) {
	records, next, err := s.store.ListArtifacts(ctx, conversationID, principalID, cursor, limit, time.Now())
	if errors.Is(err, store.ErrArtifactCursor) {
		return protocol.FaceArtifactListResult{}, ErrInvalid
	}
	if err != nil {
		return protocol.FaceArtifactListResult{}, err
	}
	result := protocol.FaceArtifactListResult{Artifacts: make([]protocol.ArtifactRef, 0, len(records)), NextCursor: next}
	for _, record := range records {
		result.Artifacts = append(result.Artifacts, record.Ref())
	}
	return result, nil
}

// Delete 幂等地停用已提交的产物，磁盘文件由回收任务清除。
func (s *Service) Delete(ctx context.Context, id string) error {
	a, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	switch a.Status {
	case protocol.ArtifactDeleted:
		return nil
	case protocol.ArtifactExpired:
		return ErrGone
	}
	err = s.store.MarkArtifactDeleted(ctx, id, time.Now())
	if !errors.Is(err, store.ErrArtifactTransition) {
		return err
	}
	a, err = s.Get(ctx, id)
	if err != nil || a.Status == protocol.ArtifactDeleted {
		return err
	}
	return ErrGone
}

// Download 是带回收保护的下载文件。在 Close 之前，磁盘占用继续计入配额。
type Download struct {
	*os.File
	release  func()
	once     sync.Once
	closeErr error
}

// Close 关闭文件并解除下载的回收保护。
func (d *Download) Close() error {
	d.once.Do(func() {
		d.closeErr = d.File.Close()
		d.release()
	})
	return d.closeErr
}

// Open 打开已校验存储路径的产物文件。调用者须负责关闭下载句柄。
func (s *Service) Open(ctx context.Context, id string) (*Download, store.ArtifactRecord, error) {
	s.readersMu.Lock()
	defer s.readersMu.Unlock()
	a, err := s.Get(ctx, id)
	if err != nil {
		return nil, a, err
	}
	if a.Status != protocol.ArtifactReady {
		return nil, a, ErrGone
	}
	return s.openLocked(ctx, a)
}

// OpenForConversation 打开指定会话与主体的 Face 上传产物，供工作区下载。
func (s *Service) OpenForConversation(ctx context.Context, conversationID, principalID, id string) (*Download, store.ArtifactRecord, error) {
	s.readersMu.Lock()
	defer s.readersMu.Unlock()
	a, err := s.GetForConversation(ctx, conversationID, principalID, id)
	if err != nil {
		return nil, a, err
	}
	if a.Direction != protocol.ArtifactFaceToHand {
		return nil, store.ArtifactRecord{}, ErrNotFound
	}
	return s.openLocked(ctx, a)
}

func (s *Service) openLocked(ctx context.Context, a store.ArtifactRecord) (*Download, store.ArtifactRecord, error) {
	id := a.ID
	if a.StorageRelpath != blobPath(id) {
		return nil, a, errors.New("invalid artifact storage path")
	}
	info, err := s.root.Lstat(a.StorageRelpath)
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("artifact blob is not a regular file")
	}
	var file *os.File
	if err == nil {
		file, err = s.root.Open(a.StorageRelpath)
	}
	if errors.Is(err, fs.ErrNotExist) {
		if current, lookup := s.Get(ctx, id); lookup == nil && current.Status != protocol.ArtifactReady {
			return nil, current, ErrGone
		}
	}
	if err != nil {
		return nil, a, fmt.Errorf("open artifact blob: %w", err)
	}
	opened, err := file.Stat()
	if err == nil && (!opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() != a.SizeBytes) {
		err = errors.New("artifact blob has changed")
	}
	if err != nil {
		file.Close()
		return nil, a, fmt.Errorf("check artifact blob: %w", err)
	}
	s.readers[id]++
	return &Download{File: file, release: func() {
		s.readersMu.Lock()
		defer s.readersMu.Unlock()
		s.readers[id]--
		if s.readers[id] == 0 {
			delete(s.readers, id)
		}
	}}, a, nil
}

func validStorageID(id string) bool {
	if len(id) != 36 || !strings.HasPrefix(id, "art_") || id != strings.ToLower(id) {
		return false
	}
	var bytes [16]byte
	_, err := hex.Decode(bytes[:], []byte(id[4:]))
	return err == nil
}

func blobPath(id string) string {
	return path.Join(id[4:6], id+".blob")
}

func tempPath(id string) string {
	return path.Join(tempDir, id+".part")
}

func (s *Service) privateDir(name string) error {
	if err := s.root.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := s.root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("artifact storage path is not a directory")
	}
	return s.root.Chmod(name, 0700)
}
