package agentcore

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/skill"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestPromptAssemblerOrdersSectionsAndOmitsEmptyOnes(t *testing.T) {
	sections := PromptAssembler{
		{Order: 400, Name: "skill_index", Content: " skill "},
		{Order: 200, Name: "z_tool_principles", Content: " tools\n"},
		{Order: 100, Name: "trust_and_security", Content: "trust"},
		{Order: 200, Name: "a_tool_principles", Content: "other"},
		{Order: 300, Name: "role_memory", Content: " \n\t"},
		{Order: 0, Name: "identity", Content: "\nidentity"},
	}
	const want = "identity\n\ntrust\n\nother\n\ntools\n\nskill"
	if got := sections.Assemble(); got != want || sections[0].Order != 400 {
		t.Fatalf("assembled prompt = %q, original sections = %+v", got, sections)
	}
}

func TestSoulResolutionPrecedenceAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mind.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	group, err := db.UpsertGroup(dir)
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "soul-test"
	if err := db.CreateSession(group.ID, sessionID); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	sessionSoul := writePromptFile(t, dir, "session.md", "session soul")
	groupSoul := writePromptFile(t, dir, "group.md", "group soul")
	localSoul := writePromptFile(t, dir, "local.md", "local soul")
	if _, err := sqlDB.Exec(`UPDATE sessions SET soul_path = ? WHERE id = ?`, sessionSoul, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`UPDATE session_groups SET soul_path = ? WHERE id = ?`, groupSoul, group.ID); err != nil {
		t.Fatal(err)
	}
	newCore := func() *Core {
		t.Helper()
		core, err := New(&captureProvider{}, &stubExecutor{})
		if err != nil {
			t.Fatal(err)
		}
		core.SetDefaultSoulPath(localSoul)
		core.SetRoleMemory("initial role memory")
		if err := core.SetStore(db, sessionID); err != nil {
			t.Fatal(err)
		}
		return core
	}
	first := newCore()
	initial, digest := first.promptSnapshot()
	if !strings.HasPrefix(initial, "session soul\n\n") || !strings.HasSuffix(initial, "initial role memory") {
		t.Fatalf("session Soul and Role memory not loaded: %q", initial)
	}
	for _, test := range []struct{ path, fallback string }{
		{sessionSoul, "group soul"}, {groupSoul, "local soul"}, {localSoul, strings.TrimSpace(defaultSoul)},
	} {
		if err := os.Remove(test.path); err != nil {
			t.Fatal(err)
		}
		prompt, _ := newCore().promptSnapshot()
		if !strings.HasPrefix(prompt, test.fallback+"\n\n") {
			t.Fatalf("after removing %s, prompt = %q", test.path, prompt)
		}
	}
	first.SetRoleMemory("updated role memory")
	first.SetSoulOverride(writePromptFile(t, dir, "override.md", "new soul"))
	if prompt, currentDigest := first.promptSnapshot(); prompt != initial || currentDigest != digest {
		t.Fatal("a live conversation lost its frozen Soul/Role snapshot")
	}
}

func TestSoulRejectsInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	fallback := writePromptFile(t, dir, "fallback.md", "fallback soul")
	large := writePromptFile(t, dir, "large.md", strings.Repeat("s", (64<<10)+1))
	invalid := writePromptFile(t, dir, "utf8.md", "\xff")
	if got := resolveSoul(dir, invalid, large, fallback); got != "fallback soul" {
		t.Fatalf("invalid files overrode fallback: %q", got)
	}
	link := filepath.Join(dir, "link.md")
	if err := os.Symlink(fallback, link); err == nil {
		if got := resolveSoul(link); got != defaultSoul {
			t.Fatal("symlink was accepted as Soul")
		}
	} else {
		t.Logf("symlinks unavailable: %v", err)
	}
}

func TestChatKeepsStaticPromptAndFrozenMessagePrefix(t *testing.T) {
	db, sessionID := newContextTestStore(t)
	session, err := db.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writePromptFile(t, dir, "example.skill.md", "---\nname: example\ndescription: Index entry for example\n---\nIndex fixture")
	skills, err := skill.LoadFromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	provider := &captureProvider{}
	core, err := New(provider, &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	core.SetSkills(skills)
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	ctx := requestctx.WithAccess(t.Context(), func(context.Context) (requestctx.Access, error) {
		return requestctx.Access{Local: true, ConversationID: sessionID, GroupID: session.GroupID}, nil
	})
	oldReport := seedPromptReport(t, db, sessionID, "old-approval")
	inputs := []string{"first question", "second question", "third question"}
	chat := func(ctx context.Context, index int) *llm.LLMRequest {
		t.Helper()
		if _, err := core.Chat(ctx, inputs[index]); err != nil {
			t.Fatal(err)
		}
		return provider.request
	}
	first := chat(ctx, 0)
	second := chat(ctx, 1)
	if err := core.SetMode("yolo"); err != nil {
		t.Fatal(err)
	}
	newReport := seedPromptReport(t, db, sessionID, "new-approval")
	third := chat(WithExplicitReferences(ctx,
		[]ActivatedSkill{{Name: "example", Content: "activated body </skill>"}},
		[]BoundPath{{Token: "@a&b", HandID: "hand-1", Path: "dir/<file>"}}), 2)
	for i, pair := range [][2]*llm.LLMRequest{{first, second}, {second, third}} {
		earlier, later := pair[0], pair[1]
		if earlier.System != later.System || len(later.Messages) <= len(earlier.Messages) ||
			!reflect.DeepEqual(earlier.Messages, later.Messages[:len(earlier.Messages)]) {
			t.Fatalf("turn %d did not retain the provider prefix", i+2)
		}
	}
	for _, forbidden := range []string{"当前安全模式:", "<security_mode>", "dir/", "activated body", oldReport, newReport, reports.ModelContextBlockStart} {
		if strings.Contains(third.System, forbidden) {
			t.Fatalf("dynamic value %q in the system prompt", forbidden)
		}
	}
	if !strings.Contains(third.System, "Index entry for example") {
		t.Fatal("skill index missing from system prompt")
	}
	firstTail, secondTail, thirdTail := reportUserContent(first), reportUserContent(second), reportUserContent(third)
	if !strings.Contains(firstTail, "<security_mode>normal</security_mode>") || !strings.Contains(firstTail, oldReport) ||
		strings.Contains(secondTail, "<runtime_context>") || !strings.Contains(thirdTail, "<security_mode>yolo</security_mode>") ||
		strings.Count(thirdTail, "<runtime_context>") != 1 || !strings.Contains(thirdTail, newReport) ||
		!strings.Contains(thirdTail, `<path token="@a&amp;b" hand_id="hand-1">dir/&lt;file&gt;</path>`) ||
		!strings.Contains(thirdTail, "activated body &lt;/skill&gt;") {
		t.Fatalf("invalid user projections: %q / %q / %q", firstTail, secondTail, thirdTail)
	}
	stored, err := db.GetMessages(sessionID)
	if err != nil || len(stored) != 6 {
		t.Fatalf("persistent history: %v, %v", stored, err)
	}
	for i, want := range inputs {
		user := stored[2*i]
		if user.Content != want || user.ContextBlocks == "" {
			t.Fatalf("user message %d = %+v", i, user)
		}
	}
	snapshot, err := db.GetSession(sessionID)
	if err != nil || snapshot.Name != inputs[0] {
		t.Fatalf("automatic conversation naming: %+v, %v", snapshot, err)
	}
	visited := 0
	_, err = db.VisitFaceMessagesBefore(sessionID, 0, 10, 100, false, func(message store.Message) bool {
		if message.Role == string(llm.RoleUser) {
			if message.Content != inputs[len(inputs)-1-visited] || message.ContextBlocks != "" {
				t.Errorf("Face received model-only context: %+v", message)
			}
			visited++
		}
		return true
	})
	if err != nil || visited != len(inputs) {
		t.Fatalf("Face history visited %d user messages: %v", visited, err)
	}
}

func writePromptFile(t *testing.T, dir, name, value string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func seedPromptReport(t *testing.T, db *store.Store, sessionID, subject string) string {
	t.Helper()
	now := time.Now()
	if err := db.CreateApproval(approval.AuditRecord{
		Request: protocol.ApprovalRequest{
			ApprovalID: subject, ConversationID: sessionID, RequestID: "source-chat", Tool: "write_file",
			Reason: "test approval", ArgsDigest: "test-args-digest", ExpiresAt: now,
		},
		Status: approval.StatusPending, CreatedAt: now.Add(-time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishApproval(subject, approval.StatusExpired, approval.Resolution{ResolvedAt: now}); err != nil {
		t.Fatal(err)
	}
	page, err := db.ListConversationReports(t.Context(), reports.Query{
		ConversationID: sessionID, VisibleKinds: []reports.SubjectKind{reports.SubjectApproval}, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, report := range page.Reports {
		if report.SubjectID == subject {
			return report.ReportID
		}
	}
	t.Fatalf("no report for %s", subject)
	return ""
}

func TestWorkspaceContextAndModelToolsAreIncremental(t *testing.T) {
	db, sessionID := newContextTestStore(t)
	provider := &captureProvider{}
	core, err := New(provider, local.New())
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	env := RuntimeContextSnapshot{
		ActiveHandID: "dev<&", HandStatus: "online", OS: "linux", Arch: "amd64", WorkDir: `/a/"b"`,
		CustomTools: []string{"z_custom", "a_custom"}, WorkspaceInstructions: "read <before> editing",
	}
	core.SetRuntimeContextProvider(func(context.Context) RuntimeContextSnapshot { return env })
	var baseline *llm.LLMRequest
	for _, test := range []struct {
		turn               string
		change             func()
		runtime, workspace bool
	}{
		{"first", nil, true, true},
		{"unchanged", nil, false, false},
		{"new instructions", func() { env.WorkspaceInstructions = strings.Repeat("界", 6000) }, false, true},
		{"switch Hand", func() { env.ActiveHandID = "second" }, true, true},
		{"offline", func() { env.HandStatus, env.WorkspaceInstructions = "offline", "" }, true, true},
		{"still offline", nil, false, false},
		{"new mode", func() {
			if err := core.SetMode("strict"); err != nil {
				t.Fatal(err)
			}
		}, true, false},
	} {
		if test.change != nil {
			test.change()
		}
		if _, err := core.Chat(t.Context(), test.turn); err != nil {
			t.Fatal(err)
		}
		last := reportUserContent(provider.request)
		if strings.Contains(last, "<runtime_context>") != test.runtime || strings.Contains(last, "<workspace_instructions ") != test.workspace {
			t.Fatalf("%s tail did not match runtime=%v workspace=%v", test.turn, test.runtime, test.workspace)
		}
		if baseline == nil {
			baseline = provider.request
			for _, want := range []string{
				`id="dev&lt;&amp;"`, `workdir="/a/&#34;b&#34;"`, "<custom_tools>a_custom, z_custom</custom_tools>", "read &lt;before&gt; editing",
			} {
				if !strings.Contains(last, want) {
					t.Errorf("first turn missing %q: %q", want, last)
				}
			}
		}
		if baseline.System != provider.request.System || !reflect.DeepEqual(baseline.Tools, provider.request.Tools) {
			t.Fatalf("%s changed the static model request", test.turn)
		}
		if test.turn == "new instructions" {
			snapshot := core.runtimeContextSnapshot(t.Context())
			if len(snapshot.WorkspaceInstructions) > 16<<10 || !utf8.ValidString(snapshot.WorkspaceInstructions) ||
				!strings.Contains(snapshot.WorkspaceInstructions, "已截断") {
				t.Fatal("workspace instructions were not bounded on a UTF-8 boundary")
			}
		}
	}

	checkTools := func(exposed bool) {
		t.Helper()
		names := make(map[string]llm.ToolDef)
		for _, tool := range provider.request.Tools {
			names[tool.Name] = tool
		}
		for _, name := range []string{"use_hand", "web_fetch", "web_search"} {
			if _, ok := names[name]; ok != exposed {
				t.Errorf("tool %s visible=%v, want %v", name, ok, exposed)
			}
			if _, available := core.Catalog().Find(name); !available {
				t.Errorf("tool %s missing from execution catalog", name)
			}
		}
		for _, name := range []string{"exec_command", "write_stdin", "read_file", "write_file", "edit_file", "grep", "list_files"} {
			props := names[name].Parameters.(map[string]any)["properties"].(map[string]any)
			if props["hand_id"] == nil {
				t.Errorf("%s model schema missing hand_id", name)
			}
			tool, _ := core.Catalog().Find(name)
			if tool.SchemaParameters()["properties"].(map[string]any)["hand_id"] != nil {
				t.Errorf("%s underlying schema mutated", name)
			}
		}
		props := names["exec_command"].Parameters.(map[string]any)["properties"].(map[string]any)
		for _, name := range []string{"durable", "task_timeout_ms", "tty", "yield_time_ms"} {
			if props[name] == nil {
				t.Errorf("exec_command model schema missing %s", name)
			}
		}
	}
	checkTools(false)
	core.SetExposeUseHand(true)
	core.SetEnableWebTools(true)
	if _, err := core.Chat(t.Context(), "configured tools"); err != nil {
		t.Fatal(err)
	}
	checkTools(true)
}

func TestRuntimeContextAvailableSecretsIncludesAntiProbeRule(t *testing.T) {
	empty := runtimeContextBlock(RuntimeContextSnapshot{SecurityMode: "normal", HandStatus: "none"}, nil)
	if strings.Contains(empty, "available_secrets") {
		t.Fatalf("empty secrets rendered block: %s", empty)
	}

	rendered := runtimeContextBlock(RuntimeContextSnapshot{
		SecurityMode: "normal",
		HandStatus:   "none",
		AvailableSecrets: []RuntimeSecret{
			{Name: "api_token", Kind: "env", Description: `Token for <prod> & "ci"`},
		},
	}, nil)
	if !strings.Contains(rendered, `<available_secrets rule="`+availableSecretsUsageRule+`">`) {
		t.Fatalf("missing anti-probe rule on <available_secrets>:\n%s", rendered)
	}
	if !strings.Contains(rendered, `<secret name="api_token" kind="env" description="Token for &lt;prod&gt; &amp; &#34;ci&#34;" />`) {
		t.Fatalf("missing escaped secret entry:\n%s", rendered)
	}
}
