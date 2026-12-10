// Peer 连接封装，提供线程安全的读写和生命周期管理。
package hub

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
)

// Peer 封装认证连接及其元数据。
type Peer struct {
	ID          string
	Type        PeerType
	PrincipalID string
	Conn        *websocket.Conn
	JoinedAt    time.Time
	hub         *Hub
	session     *protocol.Session
	Info        *protocol.HandInfo // Hand 注册时上报的静态设备信息
	transport   Transport
	inCipher    *wss.AES128GCM
	outCipher   *wss.AES128GCM

	writeOnce sync.Once
	writeGate chan struct{} // 保护 Conn 写入，gorilla/websocket 要求单 writer
	closeOnce sync.Once
}

// Key 返回 Peer 的复合身份。
func (p *Peer) Key() PeerKey {
	if p == nil {
		return PeerKey{}
	}
	return PeerKey{Type: p.Type, Label: p.ID}
}

// SessionID 返回当前连接的会话 ID。
func (p *Peer) SessionID() string {
	if p == nil || p.session == nil {
		return ""
	}
	return p.session.SessionID
}

// instanceID 仅为 Face HTTP 连接使用会话 ID；Hand 和旧版 WebSocket 使用唯一登记位。
func (p *Peer) instanceID() string {
	if p.Type == PeerFace && p.transport != nil {
		return p.SessionID()
	}
	return ""
}

// SendContext 在同一写锁内分配序号并发送，保证线序与写入顺序一致。
func (p *Peer) SendContext(ctx context.Context, env protocol.Envelope) (err error) {
	if p.transport != nil {
		return p.transport.SendContext(ctx, env)
	}
	if err := p.acquireWriter(ctx); err != nil {
		return err
	}
	defer p.releaseWriter()
	if err := ctx.Err(); err != nil {
		return err
	}
	stamped, err := p.stampOutgoing(env)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = p.Conn.Close()
		}
	}()
	if err := p.outCipher.EncryptEnvelopePayload(&stamped, json.RawMessage(env.Payload)); err != nil {
		return err
	}
	return p.writeJSONLocked(ctx, stamped)
}

func (p *Peer) writeJSONLocked(ctx context.Context, v any) error {
	deadline := time.Now().Add(writeTimeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	if err := p.Conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	interruptDone := make(chan struct{})
	stopInterrupt := context.AfterFunc(ctx, func() {
		// Close is safe concurrently with writes and reliably interrupts a blocked writer.
		_ = p.Conn.Close()
		close(interruptDone)
	})
	defer func() {
		if !stopInterrupt() {
			<-interruptDone
		}
	}()
	return p.Conn.WriteJSON(v)
}

// Close 关闭连接并清理。
func (p *Peer) Close() {
	p.closeOnce.Do(func() {
		if p.transport != nil {
			_ = p.transport.Close()
			return
		}
		if err := p.acquireWriter(context.Background()); err != nil {
			return
		}
		defer p.releaseWriter()
		p.Conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		_ = p.Conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		_ = p.Conn.Close()
	})
}

// Serve 启动读循环：读取消息 → Accept 校验 → onMessage。
// 阻塞直到连接断开。
func (p *Peer) Serve() {
	defer p.hub.RemovePeer(p)

	p.Conn.SetReadLimit(wss.MaxFrameSize)

	go p.keepalive()

	for {
		p.Conn.SetReadDeadline(time.Now().Add(readTimeout))
		_, raw, err := p.Conn.ReadMessage()
		if err != nil {
			return
		}

		env, err := protocol.StrictDecode[protocol.Envelope](raw)
		if err != nil {
			return
		}
		if err := p.session.Accept(env); err != nil {
			return
		}
		plain, err := wss.DecryptEnvelopePayload[json.RawMessage](p.inCipher, &env)
		if err != nil {
			return
		}
		env.Payload = plain
		if p.hub.onMessage != nil {
			p.hub.onMessage(p, env)
		}
	}
}

func (p *Peer) keepalive() {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for range ticker.C {
		if err := p.acquireWriter(context.Background()); err != nil {
			return
		}
		p.Conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		err := p.Conn.WriteMessage(websocket.PingMessage, nil)
		p.releaseWriter()
		if err != nil {
			return
		}
	}
}

func (p *Peer) acquireWriter(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.writeOnce.Do(func() {
		p.writeGate = make(chan struct{}, 1)
		p.writeGate <- struct{}{}
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.writeGate:
		return nil
	}
}

func (p *Peer) releaseWriter() {
	p.writeGate <- struct{}{}
}

func (p *Peer) stampOutgoing(env protocol.Envelope) (protocol.Envelope, error) {
	return p.session.Stamp(env)
}
