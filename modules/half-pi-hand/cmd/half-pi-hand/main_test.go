package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRunVersionDoesNotRequireConfig(t *testing.T) {
	var output, logs bytes.Buffer
	if err := run(context.Background(), []string{"--version"}, &output, &logs); err != nil {
		t.Fatal(err)
	}
	if output.String() != "half-pi-hand version dev\n" || logs.Len() != 0 {
		t.Fatalf("output=%q logs=%q", output.String(), logs.String())
	}
}

func TestRunRequiresOutputStreams(t *testing.T) {
	if err := run(context.Background(), nil, nil, &bytes.Buffer{}); err == nil {
		t.Fatal("run accepted nil output")
	}
	if err := run(context.Background(), nil, &bytes.Buffer{}, nil); err == nil {
		t.Fatal("run accepted nil logs")
	}
}

func TestWriteHandReadyIsStructuredAndContainsNoCredentials(t *testing.T) {
	ready := handReady{Type: "hand.ready", PID: 123, HandID: "hand-1"}
	var output bytes.Buffer
	if err := writeHandReady(&output, ready); err != nil {
		t.Fatal(err)
	}
	var decoded handReady
	if err := json.Unmarshal(output.Bytes(), &decoded); err != nil || decoded != ready {
		t.Fatalf("decoded ready = %+v, %v", decoded, err)
	}
	for _, secret := range []string{"token", "application_key"} {
		if bytes.Contains(output.Bytes(), []byte(secret)) {
			t.Fatalf("ready output contains %q: %s", secret, output.Bytes())
		}
	}
}

func TestWriteHandReadyPropagatesOutputFailure(t *testing.T) {
	err := writeHandReady(handFailingWriter{}, handReady{Type: "hand.ready"})
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("writeHandReady error = %v", err)
	}
}

type handFailingWriter struct{}

func (handFailingWriter) Write([]byte) (int, error) { return 0, context.Canceled }

func TestRunOverridesServerAndCAFile(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "hand.toml")
	if err := os.WriteFile(cfg, []byte("[hand]\nid = \"fixture-hand\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HAND_TOKEN", "11111111111111111111111111111111")
	t.Setenv("HALF_PI_HAND_APPLICATION_KEY", "22222222222222222222222222222222")
	t.Setenv("HALF_PI_HAND_SERVER", "ws://localhost:15707/ws")
	t.Setenv("HALF_PI_HAND_CA_FILE", filepath.Join(dir, "env-ca.pem"))
	var output, logs bytes.Buffer
	flagCA := filepath.Join(dir, "flag-ca.pem")
	err := run(context.Background(), []string{"--config", cfg, "--server", "grpcs://localhost:15708", "--ca-file", flagCA}, &output, &logs)
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), flagCA) || output.Len() != 0 {
		t.Fatalf("expected explicit CA lookup failure, error = %v, output = %q", err, output.String())
	}
}

func TestShouldRetryRegistrationFailures(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "network", err: errors.New("connection refused"), want: true},
		{name: "duplicate", err: status.Error(codes.AlreadyExists, "duplicate_hand"), want: true},
		{name: "unavailable", err: status.Error(codes.Unavailable, "unavailable"), want: true},
		{name: "timeout", err: status.Error(codes.DeadlineExceeded, "registration timeout"), want: true},
		{name: "authentication", err: fmt.Errorf("register: %w", status.Error(codes.Unauthenticated, "authentication_failed")), want: false},
		{name: "protocol", err: status.Error(codes.Unimplemented, "unsupported_protocol"), want: false},
		{name: "unknown", err: status.Error(codes.Unknown, "future_error"), want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := shouldRetry(test.err); got != test.want {
				t.Fatalf("shouldRetry() = %v, want %v", got, test.want)
			}
		})
	}
}
