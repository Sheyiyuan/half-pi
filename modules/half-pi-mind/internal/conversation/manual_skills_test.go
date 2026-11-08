package conversation

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/skill"
)

func TestResolveSkillReferencesSupportsNameOnlyAdmission(t *testing.T) {
	manager, _ := newTestManager(t)
	dir := t.TempDir()
	content := `---
name: manual-skill
description: Manual skill
---

# Manual

Body.`
	if err := os.WriteFile(filepath.Join(dir, "manual.skill.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	skills, err := skill.LoadFromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	manager.config.Skills = skills

	resolved, err := manager.ResolveSkillReferences([]protocol.FaceSkillReference{{Name: "manual-skill"}})
	if err != nil {
		t.Fatalf("name-only reference rejected: %v", err)
	}
	if len(resolved) != 1 || resolved[0].Name != "manual-skill" || resolved[0].Digest == "" {
		t.Fatalf("resolved reference = %+v", resolved)
	}

	if _, err := manager.ResolveSkillReferences([]protocol.FaceSkillReference{{Name: "missing"}}); err == nil {
		t.Fatal("unknown Skill was accepted")
	}

	current := manager.SkillReferences()
	if len(current) != 1 {
		t.Fatalf("skill references = %+v", current)
	}
	stale := []protocol.FaceSkillReference{{
		Name: current[0].Name, Revision: current[0].Revision + 1, Digest: current[0].Digest,
	}}
	if _, err := manager.ResolveSkillReferences(stale); err == nil {
		t.Fatal("stale revision was accepted")
	}
}
