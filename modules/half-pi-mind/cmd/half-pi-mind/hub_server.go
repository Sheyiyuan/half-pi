package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/facegateway"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/setup"
)

type runningHubServer struct {
	server     *http.Server
	listener   net.Listener
	errors     chan error
	faceURL    string
	face       *faceHTTPGateway
	handServer *grpc.Server
	handURL    string
}

type mindReady struct {
	Type    string `json:"type"`
	PID     int    `json:"pid"`
	Address string `json:"address"`
	FaceURL string `json:"face_url"`
	HandURL string `json:"hand_url"`
}

func configureComposeLocalServer(runDir string, cfg *config.ServerConfig) error {
	if !cfg.Enabled || cfg.Port != 15707 || cfg.HandGRPCPort != 15708 {
		return fmt.Errorf("--compose-local requires enabled server ports 15707 and 15708")
	}
	if cfg.TLSCertFile != "" || cfg.TLSKeyFile != "" {
		return fmt.Errorf("--compose-local uses the generated local TLS certificate")
	}
	tlsFile, err := setup.LocalGatewayTLSFile(runDir)
	if err != nil {
		return err
	}
	cfg.Host = "0.0.0.0"
	cfg.TLSCertFile = tlsFile
	cfg.TLSKeyFile = tlsFile
	return nil
}

type hubArtifactServices struct {
	face         *facegateway.Gateway
	authenticate handgrpc.ArtifactUploadAuthenticator
	begin        handgrpc.ArtifactUploadHandler
	download     handgrpc.ArtifactDownloadHandler
}

func startHubServer(cfg config.ServerConfig, wsHub *hub.Hub, tlsConfig *tls.Config, artifacts hubArtifactServices) (*runningHubServer, error) {
	if wsHub == nil {
		return nil, fmt.Errorf("Hub is required")
	}
	if cfg.Host == "" {
		return nil, fmt.Errorf("server.host is required")
	}
	if cfg.Port < 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("server.port must be between 0 and 65535")
	}
	if cfg.HandGRPCPort < 0 || cfg.HandGRPCPort > 65535 {
		return nil, fmt.Errorf("server.hand_grpc_port must be between 0 and 65535")
	}
	face := newFaceHTTPGateway(wsHub)
	face.backend = artifacts.face
	handler, err := face.routes(cfg)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, fmt.Errorf("listen Face HTTPS endpoint: %w", err)
	}
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		listener.Close()
		return nil, fmt.Errorf("resolve Mind Hub address: %w", err)
	}
	handListener, err := net.Listen("tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.HandGRPCPort)))
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("listen Hand gRPC endpoint: %w", err)
	}
	handServer := handgrpc.NewServer(tlsConfig, func(ctx context.Context, cred handgrpc.Credentials, stream handgrpc.Stream) error {
		err := wsHub.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerHand, Label: cred.Label}, cred.Token, cred.ApplicationKey, &cred.Info, stream)
		switch {
		case errors.Is(err, hub.ErrTransportUnauthenticated):
			return status.Error(codes.Unauthenticated, "authentication failed")
		case errors.Is(err, hub.ErrTransportDuplicate):
			return status.Error(codes.AlreadyExists, "Hand already connected")
		case errors.Is(err, hub.ErrTransportClosed):
			return status.Error(codes.Unavailable, "gateway shutting down")
		default:
			return err
		}
	}, handgrpc.WithArtifactUpload(artifacts.authenticate, artifacts.begin),
		handgrpc.WithArtifactDownload(artifacts.authenticate, artifacts.download))
	grpc_health_v1.RegisterHealthServer(handServer, health.NewServer())
	server := &runningHubServer{
		server:   &http.Server{Handler: handler, TLSConfig: tlsConfig.Clone(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second},
		listener: listener, errors: make(chan error, 2),
		faceURL:    (&url.URL{Scheme: "https", Host: net.JoinHostPort(cfg.Host, port)}).String(),
		face:       face,
		handServer: handServer,
		handURL:    (&url.URL{Scheme: "grpcs", Host: handListener.Addr().String()}).String(),
	}
	var serving sync.WaitGroup
	serving.Add(2)
	go func() {
		defer serving.Done()
		err := server.server.ServeTLS(listener, "", "")
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			server.errors <- fmt.Errorf("serve Face HTTPS endpoint: %w", err)
		}
	}()
	go func() {
		defer serving.Done()
		if err := handServer.Serve(handListener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			server.errors <- fmt.Errorf("serve Hand gRPC endpoint: %w", err)
		}
	}()
	go func() {
		serving.Wait()
		close(server.errors)
	}()
	return server, nil
}

func (s *runningHubServer) ready(pid int) mindReady {
	return mindReady{Type: "mind.ready", PID: pid, Address: s.listener.Addr().String(), FaceURL: s.faceURL, HandURL: s.handURL}
}

func (s *runningHubServer) shutdown(ctx context.Context) error {
	s.handServer.Stop()
	s.face.close()
	return s.server.Shutdown(ctx)
}

func writeMindReady(output io.Writer, ready mindReady) error {
	if output == nil {
		return fmt.Errorf("ready output is required")
	}
	if err := json.NewEncoder(output).Encode(ready); err != nil {
		return fmt.Errorf("write Mind ready message: %w", err)
	}
	return nil
}
