package artifact

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const (
	// TransferTicketTTL 是上传票据的最长可消费时限。
	TransferTicketTTL = 5 * time.Minute
	maxHandUploads    = 2
)

// Binding 携带授权后的会话、文件参数和远程运行身份。
type Binding struct {
	ConversationID string
	RequestID      string
	PrincipalID    string
	HandID         string
	SessionID      string
	RunID          string
	Path           string
	Title          string
	DisplayName    string
	// Validate 在接纳和提交前复核运行及连接仍然有效。
	Validate func() bool
}

// TransferTicket 是仅用于指定 Hand 运行的一次性上传凭据。
type TransferTicket struct {
	Token      string
	ArtifactID string
	MaxBytes   int64
	ExpiresAt  time.Time
}

type grant struct {
	ticket   TransferTicket
	record   store.ArtifactRecord
	identity handgrpc.ArtifactUploadIdentity
	validate func() bool
}

// Issue 在派发获准的远程运行前创建待上传记录和短期票据。
func (s *Service) Issue(ctx context.Context, binding Binding) (TransferTicket, error) {
	if binding.HandID == "" || binding.SessionID == "" || binding.RunID == "" || binding.Validate == nil {
		return TransferTicket{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return TransferTicket{}, err
	}
	a, err := s.createRecord(ctx, binding)
	if err != nil {
		return TransferTicket{}, err
	}
	ticket := TransferTicket{Token: rand.Text(), ArtifactID: a.ID, MaxBytes: s.MaxFileBytes(), ExpiresAt: a.CreatedAt.Add(TransferTicketTTL)}
	s.tickets[ticket.Token] = grant{
		ticket: ticket, record: a, validate: binding.Validate,
		identity: handgrpc.ArtifactUploadIdentity{HandID: binding.HandID, SessionID: binding.SessionID},
	}
	return ticket, nil
}

// Revoke 使未使用的票据失效，或取消其正在接收的上传。
func (s *Service) Revoke(token string) {
	s.mu.Lock()
	grant, pending := s.tickets[token]
	delete(s.tickets, token)
	if active := s.active[token]; active != nil {
		active.cancel()
	}
	s.mu.Unlock()
	if pending {
		s.reportCleanupError(s.failUpload(grant.record))
	}
}

// BeginUpload 验证已认证连接、运行和票据声明，原子消费票据并接纳上传。
func (s *Service) BeginUpload(ctx context.Context, identity handgrpc.ArtifactUploadIdentity, header handgrpc.ArtifactUploadHeader) (handgrpc.ArtifactUploadSink, error) {
	deadline, bounded := ctx.Deadline()
	if !bounded || time.Until(deadline) > TransferTicketTTL {
		return nil, status.Error(codes.InvalidArgument, "artifact upload requires a deadline of at most five minutes")
	}
	s.mu.Lock()
	g, ok := s.tickets[header.Ticket]
	s.mu.Unlock()
	if !ok || identity != g.identity || !g.validate() {
		return nil, status.Error(codes.PermissionDenied, "invalid artifact transfer ticket")
	}

	s.mu.Lock()
	if _, ok := s.tickets[header.Ticket]; !ok {
		s.mu.Unlock()
		return nil, status.Error(codes.PermissionDenied, "invalid artifact transfer ticket")
	}
	delete(s.tickets, header.Ticket)
	var sink *upload
	var err error
	switch now := time.Now(); {
	case !g.ticket.ExpiresAt.After(now), !g.record.ExpiresAt.After(now):
		err = status.Error(codes.PermissionDenied, "artifact transfer ticket expired")
	case header.Filename != g.record.Filename || header.DeclaredSize < 0:
		err = status.Error(codes.InvalidArgument, "artifact upload metadata does not match the approved file")
	case header.DeclaredSize > g.ticket.MaxBytes:
		err = status.Error(codes.ResourceExhausted, "artifact exceeds upload limit")
	default:
		sink, g.record, err = s.beginLocked(ctx, header.Ticket, g.record, header.DeclaredSize, g.ticket.MaxBytes, validateUploadRun(g.validate))
	}
	s.mu.Unlock()
	if err == nil {
		return sink, nil
	}
	s.reportCleanupError(s.failUpload(g.record))
	return nil, err
}

func (s *Service) createRecord(ctx context.Context, binding Binding) (store.ArtifactRecord, error) {
	risk, _ := security.ClassifyArtifactPath(binding.Path)
	if binding.ConversationID == "" || binding.PrincipalID == "" || risk == security.RiskForbidden ||
		binding.DisplayName != "" && !security.ValidArtifactFilename(binding.DisplayName) {
		return store.ArtifactRecord{}, ErrInvalid
	}
	digest := sha256.Sum256([]byte(binding.Path))
	a := store.ArtifactRecord{
		Direction:      protocol.ArtifactHandToFace,
		ConversationID: binding.ConversationID, RequestID: binding.RequestID, PrincipalID: binding.PrincipalID,
		HandID: binding.HandID, RunID: binding.RunID,
		Filename: tools.ArtifactFilename(binding.Path, binding.DisplayName), Title: binding.Title,
		SourcePathDigest: hex.EncodeToString(digest[:]),
	}
	return s.createUpload(ctx, a)
}

func (s *Service) createUpload(ctx context.Context, a store.ArtifactRecord) (store.ArtifactRecord, error) {
	var id [16]byte
	rand.Read(id[:])
	now := time.Now().UTC()
	a.ID = "art_" + hex.EncodeToString(id[:])
	a.Status = store.ArtifactUploading
	a.CreatedAt = now
	a.ExpiresAt = now.Add(s.opts.TTL)
	if err := s.store.CreateArtifactUpload(ctx, a); err != nil {
		return store.ArtifactRecord{}, err
	}
	return a, nil
}
