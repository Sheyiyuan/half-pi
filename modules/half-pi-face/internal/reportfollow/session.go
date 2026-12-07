package reportfollow

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/client"
)

const commandTimeout = 10 * time.Second

type reconnectError struct{ error }

func (e reconnectError) Unwrap() error { return e.error }

type commandError struct {
	operation protocol.FaceOperation
	code      protocol.FaceErrorCode
	accepted  bool
}

func (e *commandError) Error() string {
	return fmt.Sprintf("report follow %s failed (%s)", e.operation, e.code)
}

type session struct {
	conn      client.Connection
	replies   chan protocol.Envelope
	hints     chan struct{}
	readErr   error
	requestNo uint64
}

func newSession(ctx context.Context, conn client.Connection, conversationID string) *session {
	s := &session{conn: conn, replies: make(chan protocol.Envelope, 2), hints: make(chan struct{}, 1)}
	go s.read(ctx, conversationID)
	return s
}

func (s *session) read(ctx context.Context, conversationID string) {
	defer close(s.replies)
	for {
		env, err := s.conn.Read()
		if err != nil {
			s.readErr = reconnectError{fmt.Errorf("read report connection: %w", err)}
			return
		}
		if err := protocol.ValidateFacePayload(env.Type, env.Payload); err != nil {
			s.readErr = fmt.Errorf("invalid response on report connection: %w", err)
			return
		}
		if env.Type == protocol.TypeFaceEvent {
			event, _ := protocol.DecodePayload[protocol.FaceEvent](&env)
			if event.Type == protocol.FaceEventReportChanged && event.ConversationID == conversationID {
				select {
				case s.hints <- struct{}{}:
				default:
				}
			}
			continue
		}
		select {
		case s.replies <- env:
		case <-ctx.Done():
			s.readErr = ctx.Err()
			return
		}
	}
}

func (s *session) nextMeta(conversationID string) protocol.FaceCommandMeta {
	s.requestNo++
	return protocol.FaceCommandMeta{RequestID: fmt.Sprintf("report-follow-%d", s.requestNo), ConversationID: conversationID}
}

func (s *session) command(ctx context.Context, typ string, operation protocol.FaceOperation, meta protocol.FaceCommandMeta, payload any) (json.RawMessage, error) {
	request, err := protocol.NewEnvelope(meta.RequestID, typ, payload)
	if err != nil {
		return nil, err
	}
	if err := protocol.ValidateFacePayload(typ, request.Payload); err != nil {
		return nil, fmt.Errorf("invalid %s request: %w", operation, err)
	}
	if err := s.conn.Send(*request); err != nil {
		return nil, reconnectError{fmt.Errorf("send report %s request: %w", operation, err)}
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	accepted := false
	for {
		select {
		case <-ctx.Done():
			return nil, reconnectError{ctx.Err()}
		case env, ok := <-s.replies:
			if !ok {
				return nil, s.readErr
			}
			switch env.Type {
			case protocol.TypeFaceAccepted:
				reply, _ := protocol.DecodePayload[protocol.FaceAccepted](&env)
				if accepted || reply.RequestID != meta.RequestID || reply.ConversationID != meta.ConversationID || reply.Operation != operation {
					return nil, fmt.Errorf("unexpected report follow acceptance")
				}
				if operation == protocol.FaceOperationSubscribe {
					return nil, nil
				}
				accepted = true
			case protocol.TypeFaceResult:
				reply, _ := protocol.DecodePayload[protocol.FaceResult](&env)
				if !accepted || reply.RequestID != meta.RequestID || reply.ConversationID != meta.ConversationID {
					return nil, fmt.Errorf("unexpected report follow result")
				}
				if reply.Status != protocol.FaceResultSucceeded {
					failure := &commandError{operation: operation, code: reply.ErrorCode, accepted: true}
					if reply.Status == protocol.FaceResultTimedOut {
						return nil, reconnectError{failure}
					}
					return nil, failure
				}
				if err := protocol.ValidateFaceResultData(operation, reply.Data); err != nil {
					return nil, fmt.Errorf("invalid %s result: %w", operation, err)
				}
				return reply.Data, nil
			case protocol.TypeFaceError:
				reply, _ := protocol.DecodePayload[protocol.FaceError](&env)
				if reply.RequestID != meta.RequestID && reply.RequestID != "" ||
					reply.ConversationID != meta.ConversationID && reply.ConversationID != "" {
					return nil, fmt.Errorf("unexpected report follow command error")
				}
				failure := &commandError{operation: operation, code: reply.Code}
				if reply.Retryable && reply.Code != protocol.FaceErrorForbidden && reply.Code != protocol.FaceErrorUnauthorized {
					return nil, reconnectError{failure}
				}
				return nil, failure
			default:
				return nil, fmt.Errorf("unexpected report follow response type %q", env.Type)
			}
		}
	}
}
