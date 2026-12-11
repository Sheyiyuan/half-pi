package remoteexec

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
)

func TestTaskServiceRejectsReplacementPrincipalWithSameLabel(t *testing.T) {
	const (
		handLabel    = "reused-hand"
		oldPrincipal = "principal-old"
		newPrincipal = "principal-new"
		sessionID    = "session-a"
		taskID       = "task-owned-by-old"
		legacyTaskID = "task-legacy-no-principal"
		token        = "11111111111111111111111111111111"
		appKey       = "22222222222222222222222222222222"
	)

	var mu sync.Mutex
	activePrincipal := oldPrincipal

	wsHub := hub.New()
	wsHub.OnHandshake(func(key hub.PeerKey) (hub.Authentication, error) {
		mu.Lock()
		principal := activePrincipal
		mu.Unlock()
		return hub.Authentication{Token: token, ApplicationKey: appKey, PrincipalID: principal}, nil
	})
	authority := NewAuthority(wsHub, NewRegistry(), nil)
	wsHub.OnMessage(authority.HandleHandMessage)
	wsHub.OnDisconnect(authority.HandleHandDisconnect)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil); err == nil {
			_ = wsHub.ServeWS(conn)
		}
	}))
	t.Cleanup(func() {
		_ = authority.Close()
		server.Close()
	})

	connectHand := func() (*wss.SessionConn, *hub.Peer) {
		t.Helper()
		conn, err := wss.NewClient("ws" + strings.TrimPrefix(server.URL, "http")).ConnectAndRegister(wss.Credentials{
			Label: handLabel, Type: hub.PeerHand, Token: token, ApplicationKey: appKey,
			Info: &protocol.HandInfo{Hostname: "test", OS: "linux", Arch: "amd64"},
		})
		if err != nil {
			t.Fatal(err)
		}
		var peer *hub.Peer
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			if peer = wsHub.PeerByType(hub.PeerHand, handLabel); peer != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if peer == nil {
			t.Fatal("registered Hand peer not found")
		}
		return conn, peer
	}

	handA, peerA := connectHand()
	if peerA.PrincipalID != oldPrincipal {
		t.Fatalf("peerA.PrincipalID = %q, want %q", peerA.PrincipalID, oldPrincipal)
	}

	now := time.Now().Truncate(time.Millisecond)
	store := &memoryTaskStore{}
	for _, task := range []Task{
		{
			TaskID: taskID, SessionID: sessionID, HandID: handLabel, HandPrincipalID: peerA.PrincipalID,
			Tool: "exec_command", ArgsDigest: "digest-1", DetailMode: protocol.FaceDetailModeTransparent,
			Status: protocol.TaskRunning, CreatedAt: now, StartedAt: now, UpdatedAt: now,
		},
		{
			TaskID: legacyTaskID, SessionID: sessionID, HandID: handLabel, HandPrincipalID: "",
			Tool: "exec_command", ArgsDigest: "digest-legacy", DetailMode: protocol.FaceDetailModeTransparent,
			Status: protocol.TaskRunning, CreatedAt: now, StartedAt: now, UpdatedAt: now,
		},
	} {
		if err := store.CreateRemoteTask(task); err != nil {
			t.Fatal(err)
		}
	}

	// 模拟删除旧 Hand 凭据并断开旧连接，随后用相同 label 注册新主体 Hand B。
	_ = handA.Conn.Close()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if wsHub.PeerByType(hub.PeerHand, handLabel) == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	activePrincipal = newPrincipal
	mu.Unlock()

	handB, peerB := connectHand()
	t.Cleanup(func() { _ = handB.Conn.Close() })
	if peerB.PrincipalID != newPrincipal {
		t.Fatalf("peerB.PrincipalID = %q, want %q", peerB.PrincipalID, newPrincipal)
	}

	// 监控替换 Hand B，确认 Mind 不会向其发送任何状态、日志、结果、取消或对账请求。
	unexpected := make(chan protocol.Envelope, 4)
	go func() {
		for {
			env, err := handB.Read()
			if err != nil {
				return
			}
			unexpected <- env
		}
	}()

	service := NewTaskService(authority, store)
	ctx := context.Background()

	for _, id := range []string{taskID, legacyTaskID} {
		if _, err := service.Get(ctx, sessionID, id); !errors.Is(err, ErrHandPrincipalMismatch) {
			t.Fatalf("Get(%s) err = %v, want ErrHandPrincipalMismatch", id, err)
		}
		if _, err := service.ReadLog(ctx, sessionID, id, 0, 64); !errors.Is(err, ErrHandPrincipalMismatch) {
			t.Fatalf("ReadLog(%s) err = %v, want ErrHandPrincipalMismatch", id, err)
		}
		if _, err := service.ReadTransparentLog(ctx, sessionID, id, 0, 64); !errors.Is(err, ErrHandPrincipalMismatch) {
			t.Fatalf("ReadTransparentLog(%s) err = %v, want ErrHandPrincipalMismatch", id, err)
		}
		if _, err := service.Result(ctx, sessionID, id); !errors.Is(err, ErrHandPrincipalMismatch) {
			t.Fatalf("Result(%s) err = %v, want ErrHandPrincipalMismatch", id, err)
		}
		if _, err := service.Cancel(ctx, sessionID, id, "stop"); !errors.Is(err, ErrHandPrincipalMismatch) || !errors.Is(err, ErrTaskCancelUnconfirmed) {
			t.Fatalf("Cancel(%s) err = %v, want ErrHandPrincipalMismatch + ErrTaskCancelUnconfirmed", id, err)
		}
		if err := service.reconcileTask(ctx, peerB, TaskReconcileCandidate{TaskID: id, SessionID: sessionID}); !errors.Is(err, ErrHandPrincipalMismatch) {
			t.Fatalf("reconcileTask(%s) err = %v, want ErrHandPrincipalMismatch", id, err)
		}
	}

	tasks, err := service.List(sessionID)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("List() = %+v, %v", tasks, err)
	}
	for _, task := range tasks {
		if !task.Stale {
			t.Fatalf("task %s should be marked stale when online Hand has different principal", task.TaskID)
		}
	}

	select {
	case env := <-unexpected:
		t.Fatalf("replacement Hand received unexpected message: %+v", env)
	case <-time.After(100 * time.Millisecond):
	}
}
