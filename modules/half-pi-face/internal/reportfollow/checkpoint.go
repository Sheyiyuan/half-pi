package reportfollow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const maxCheckpointBytes = 4096

type checkpoint struct {
	Version        int    `json:"version"`
	ServerDigest   string `json:"server_digest"`
	PrincipalID    string `json:"principal_id"`
	ConversationID string `json:"conversation_id"`
	ReportID       string `json:"report_id"`
}

func loadCheckpoint(path, serverURL, conversationID string) (checkpoint, error) {
	digest := sha256.Sum256([]byte(serverURL))
	binding := checkpoint{Version: 1, ServerDigest: hex.EncodeToString(digest[:]), ConversationID: conversationID}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return binding, nil
	}
	if err != nil {
		return checkpoint{}, fmt.Errorf("inspect report checkpoint: %w", err)
	}
	if !info.Mode().IsRegular() {
		return checkpoint{}, fmt.Errorf("report checkpoint must be a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return checkpoint{}, fmt.Errorf("open report checkpoint: %w", err)
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxCheckpointBytes+1))
	if err != nil {
		return checkpoint{}, fmt.Errorf("read report checkpoint: %w", err)
	}
	if len(raw) > maxCheckpointBytes {
		return checkpoint{}, fmt.Errorf("report checkpoint exceeds size limit")
	}
	saved, err := protocol.StrictDecode[checkpoint](raw)
	if err != nil {
		return checkpoint{}, fmt.Errorf("decode report checkpoint: %w", err)
	}
	if saved.Version != binding.Version || saved.PrincipalID == "" || saved.ReportID == "" {
		return checkpoint{}, fmt.Errorf("invalid report checkpoint")
	}
	if saved.ServerDigest != binding.ServerDigest || saved.ConversationID != binding.ConversationID {
		return checkpoint{}, fmt.Errorf("report checkpoint belongs to another server or conversation")
	}
	return saved, nil
}

func saveCheckpoint(path string, saved checkpoint) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".report-cursor-*")
	if err != nil {
		return fmt.Errorf("create report checkpoint: %w", err)
	}
	defer os.Remove(file.Name())
	writeErr := restrictCheckpointFile(file)
	if writeErr == nil {
		writeErr = json.NewEncoder(file).Encode(saved)
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write report checkpoint: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("replace report checkpoint: %w", err)
	}
	return nil
}
