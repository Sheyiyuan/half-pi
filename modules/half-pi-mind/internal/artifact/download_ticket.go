package artifact

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// DownloadBinding 指定可下载 Face 产物的已授权远程运行及其在线连接。
type DownloadBinding struct {
	ArtifactID     string
	ConversationID string
	PrincipalID    string
	HandID         string
	SessionID      string
	RunID          string
	// Validate 复核当前连接和运行是否仍可接收此产物。
	Validate func() bool
}

// DownloadTicket 是仅用于指定产物和 Hand 运行的一次性下载票据。
type DownloadTicket struct {
	Token      string
	ArtifactID string
	HandID     string
	RunID      string
	MaxBytes   int64
	ExpiresAt  time.Time
}

type downloadGrant struct {
	ticket  DownloadTicket
	binding DownloadBinding
}

// IssueDownload 为当前会话和主体的可用 Face 产物签发下载票据。
func (s *Service) IssueDownload(ctx context.Context, binding DownloadBinding) (DownloadTicket, error) {
	if binding.HandID == "" || binding.SessionID == "" || binding.RunID == "" || binding.Validate == nil {
		return DownloadTicket{}, ErrInvalid
	}
	a, err := s.GetForConversation(ctx, binding.ConversationID, binding.PrincipalID, binding.ArtifactID)
	if err != nil {
		return DownloadTicket{}, err
	}
	if a.Direction != protocol.ArtifactFaceToHand {
		return DownloadTicket{}, ErrNotFound
	}
	if a.SizeBytes > s.MaxFileBytes() {
		return DownloadTicket{}, ErrQuotaExceeded
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return DownloadTicket{}, err
	}
	if err := ctx.Err(); err != nil {
		return DownloadTicket{}, err
	}
	ticket := DownloadTicket{
		Token: rand.Text(), ArtifactID: a.ID, HandID: binding.HandID, RunID: binding.RunID,
		MaxBytes: s.MaxFileBytes(), ExpiresAt: time.Now().Add(TransferTicketTTL),
	}
	s.downloadTickets[ticket.Token] = downloadGrant{ticket: ticket, binding: binding}
	return ticket, nil
}

// RevokeDownload 作废待用票据并取消已用该票据打开的下载。
func (s *Service) RevokeDownload(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.downloadTickets, token)
	if cancel := s.activeDownloads[token]; cancel != nil {
		cancel()
	}
}

// BeginDownload 消费票据，并打开与在线 Hand 和已授权运行绑定的文件。
func (s *Service) BeginDownload(ctx context.Context, identity handgrpc.ArtifactUploadIdentity, request handgrpc.ArtifactDownloadRequest) (handgrpc.ArtifactDownloadHeader, io.ReadCloser, error) {
	var header handgrpc.ArtifactDownloadHeader
	s.mu.Lock()
	grant, ok := s.downloadTickets[request.Ticket]
	s.mu.Unlock()
	if !ok || grant.ticket.ArtifactID != request.ArtifactID || grant.ticket.HandID != identity.HandID ||
		grant.binding.SessionID != identity.SessionID || !grant.binding.Validate() {
		return header, nil, status.Error(codes.PermissionDenied, "invalid artifact download ticket")
	}
	ctx, release, err := s.consumeDownload(ctx, request.Ticket)
	if err != nil {
		return header, nil, err
	}
	binding := grant.binding
	file, a, err := s.OpenForConversation(ctx, binding.ConversationID, binding.PrincipalID, binding.ArtifactID)
	if err != nil {
		release()
		return header, nil, downloadStatus(err)
	}
	if a.SizeBytes > grant.ticket.MaxBytes {
		file.Close()
		release()
		return header, nil, status.Error(codes.ResourceExhausted, "artifact exceeds download ticket limit")
	}
	header = handgrpc.ArtifactDownloadHeader{
		ArtifactID: a.ID, Filename: a.Filename, MediaType: a.MediaType, TotalBytes: a.SizeBytes, SHA256: a.SHA256,
	}
	return header, &ticketDownload{file: file, service: s, ctx: ctx, binding: binding, release: release}, nil
}

func (s *Service) consumeDownload(ctx context.Context, token string) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	grant, ok := s.downloadTickets[token]
	delete(s.downloadTickets, token)
	if !ok || !grant.ticket.ExpiresAt.After(time.Now()) {
		return nil, nil, status.Error(codes.PermissionDenied, "invalid artifact download ticket")
	}
	lifetime, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	s.activeDownloads[token] = cancel
	return lifetime, func() {
		stop()
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.activeDownloads, token)
	}, nil
}

type ticketDownload struct {
	file    *Download
	service *Service
	ctx     context.Context
	binding DownloadBinding
	release func()
}

func (d *ticketDownload) Read(data []byte) (int, error) {
	if err := d.ctx.Err(); err != nil {
		return 0, err
	}
	if !d.binding.Validate() {
		return 0, status.Error(codes.PermissionDenied, "artifact download run is no longer active")
	}
	n, err := d.file.Read(data)
	if errors.Is(err, io.EOF) {
		// 发送提交帧前再次确认产物仍可用。
		if _, current := d.service.GetForConversation(d.ctx, d.binding.ConversationID, d.binding.PrincipalID, d.binding.ArtifactID); current != nil {
			return n, downloadStatus(current)
		}
	}
	return n, err
}

func (d *ticketDownload) Close() error {
	d.release()
	return d.file.Close()
}

func downloadStatus(err error) error {
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrGone) {
		return status.Error(codes.NotFound, "artifact is no longer available")
	}
	return err
}
