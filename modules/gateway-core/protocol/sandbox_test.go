package protocol

import (
	"encoding/json"
	"testing"
)

func TestHandInfoAndSummarySandboxValidation(t *testing.T) {
	info := HandInfo{
		OS:       "linux",
		Arch:     "amd64",
		Hostname: "dev-box",
		WorkDir:  "/workspace",
		Sandbox: &SandboxInfo{
			Mode:         "workspace-write",
			Backend:      "bwrap",
			AllowNetwork: true,
			Available:    true,
		},
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("marshal HandInfo: %v", err)
	}
	decoded, err := StrictDecode[HandInfo](raw)
	if err != nil {
		t.Fatalf("decode HandInfo: %v", err)
	}
	if decoded.Sandbox == nil || *decoded.Sandbox != *info.Sandbox {
		t.Fatalf("decoded sandbox = %+v, want %+v", decoded.Sandbox, info.Sandbox)
	}

	validSummary := HandSummary{
		HandID:    "hand-1",
		Hostname:  "dev-box",
		OS:        "linux",
		Arch:      "amd64",
		WorkDir:   "/workspace",
		Connected: true,
		Sandbox:   info.Sandbox,
	}
	if err := validateHandSummary(validSummary); err != nil {
		t.Fatalf("valid HandSummary rejected: %v", err)
	}

	invalidMode := validSummary
	invalidMode.Sandbox = &SandboxInfo{Mode: "bogus", Backend: "bwrap", AllowNetwork: true, Available: true}
	if err := validateHandSummary(invalidMode); err == nil {
		t.Fatalf("expected invalid sandbox mode to fail validation")
	}

	invalidBackend := validSummary
	invalidBackend.Sandbox = &SandboxInfo{Mode: "workspace-write", Backend: "docker", AllowNetwork: true, Available: true}
	if err := validateHandSummary(invalidBackend); err == nil {
		t.Fatalf("expected invalid sandbox backend to fail validation")
	}
}
