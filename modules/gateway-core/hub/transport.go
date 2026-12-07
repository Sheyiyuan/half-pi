package hub

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

var (
	// ErrTransportUnauthenticated 表示节点凭据无效或已经撤销。
	ErrTransportUnauthenticated = errors.New("authentication failed")
	// ErrTransportDuplicate 表示同一节点已在线或正在注册。
	ErrTransportDuplicate = errors.New("peer already connected")
	// ErrTransportClosed 表示 Hub 已关闭。
	ErrTransportClosed = errors.New("hub is closed")
)

// Transport 是标准协议端点与 Hub 之间的一条已加密连接。
type Transport interface {
	Read() (protocol.Envelope, error)
	SendContext(context.Context, protocol.Envelope) error
	Ready(sessionID string) error
	Close() error
}

// ServeTransport 校验凭据、登记连接并分发消息，直至连接关闭。
func (h *Hub) ServeTransport(ctx context.Context, key PeerKey, token, applicationKey string, info *protocol.HandInfo, transport Transport) error {
	if (key.Type != PeerHand && key.Type != PeerFace) || !labelPattern.MatchString(key.Label) {
		return ErrTransportUnauthenticated
	}
	if (key.Type == PeerHand && (info == nil || info.OS == "" || info.Arch == "" || info.Hostname == "")) || (key.Type == PeerFace && info != nil) {
		return fmt.Errorf("invalid peer information")
	}
	peer, err := h.reserveTransport(key, token, applicationKey, info, transport)
	if err != nil {
		return err
	}
	defer peer.Close()
	defer h.releaseReservation(peer)
	stopClose := context.AfterFunc(ctx, peer.Close)
	defer stopClose()
	if err := transport.Ready(peer.SessionID()); err != nil {
		return fmt.Errorf("write registration: %w", err)
	}
	if err := h.promotePeer(peer); err != nil {
		return ErrTransportUnauthenticated
	}
	defer h.RemovePeer(peer)
	if h.connectFn != nil {
		h.connectFn(peer)
	}

	for {
		env, err := transport.Read()
		if errors.Is(err, io.EOF) || ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("read transport: %w", err)
		}
		if h.PeerByType(key.Type, key.Label) != peer {
			return ErrTransportUnauthenticated
		}
		env.SessionID, env.From, env.To = peer.SessionID(), peer.ID, h.ID
		if h.onMessage != nil {
			h.onMessage(peer, env)
		}
	}
}

// AuthorizeTransport 将独立的 HTTP 请求绑定到同一认证连接和当前持久主体。
func (h *Hub) AuthorizeTransport(key PeerKey, token, applicationKey, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	peer := h.peers[key]
	if peer == nil {
		peer = h.reservations[key]
	}
	if peer == nil || peer.SessionID() != sessionID {
		return false
	}
	auth, err := h.authenticateRegister(key)
	return err == nil && auth.PrincipalID == peer.PrincipalID && authMatches(auth, token, applicationKey)
}

func (h *Hub) reserveTransport(key PeerKey, token, applicationKey string, info *protocol.HandInfo, transport Transport) (*Peer, error) {
	sessionID, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	session, err := protocol.NewSession(h.ID, key.Label, sessionID)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrTransportClosed
	}
	// 撤销在凭据删除后取得同一锁，确保能移除任何使用旧凭据建立的登记。
	auth, err := h.authenticateRegister(key)
	if err != nil || !authMatches(auth, token, applicationKey) {
		return nil, ErrTransportUnauthenticated
	}
	if h.peers[key] != nil || h.reservations[key] != nil {
		return nil, ErrTransportDuplicate
	}
	peer := &Peer{
		ID: key.Label, Type: key.Type, PrincipalID: auth.PrincipalID,
		JoinedAt: time.Now(), hub: h, session: session, Info: info, transport: transport,
	}
	h.reservations[key] = peer
	return peer, nil
}

func authMatches(auth Authentication, token, applicationKey string) bool {
	tokenMatch := subtle.ConstantTimeCompare([]byte(token), []byte(auth.Token))
	keyMatch := subtle.ConstantTimeCompare([]byte(applicationKey), []byte(auth.ApplicationKey))
	return tokenMatch&keyMatch == 1
}
