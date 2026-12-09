package executor

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCatalogInternalAndArraySchema(t *testing.T) {
	catalog := NewCatalog()
	tool := Tool{
		Name: "edit", Annotations: ToolAnnotations{Group: "fs", WorkspaceBound: true, Destructive: true},
		Parameters: &ObjectSchema{Properties: []PropertySchema{
			{Name: "expected_sha256", Type: "string", Internal: true},
			{Name: "edits", Type: "array", Items: &ObjectSchema{
				Properties: []PropertySchema{
					{Name: "old_string", Type: "string", Review: ReviewRedact},
					{Name: "replace_all", Type: "boolean"},
					{Name: "private", Type: "string", Internal: true},
				},
				Required: []string{"old_string"},
			}},
		}},
	}
	catalog.MustRegister(tool)
	tool.Parameters.Properties[1].Items.Required[0] = "mutated"
	stored, _ := catalog.Find(tool.Name)
	if stored.Annotations != tool.Annotations {
		t.Fatalf("annotations = %+v", stored.Annotations)
	}
	public, _ := json.Marshal(stored.SchemaParameters())
	if strings.Contains(string(public), "expected_sha256") || strings.Contains(string(public), "private") ||
		!strings.Contains(string(public), `"items":{`) || !strings.Contains(string(public), `"required":["old_string"]`) {
		t.Fatalf("JSON Schema = %s", public)
	}

	valid := json.RawMessage(`{"expected_sha256":"sha256:trusted","edits":[{"old_string":"secret","replace_all":false,"private":"trusted"}]}`)
	if _, err := catalog.Freeze(Invocation{Tool: tool.Name, Args: valid}); err != nil {
		t.Fatal(err)
	}
	review, complete, err := ProjectReviewArgs(stored, valid)
	if err != nil || !complete || strings.Contains(string(review), "secret") || !strings.Contains(string(review), "[redacted]") {
		t.Fatalf("review projection = %s, %t, %v", review, complete, err)
	}
	for _, invalid := range []string{
		`{"expected_sha256":false}`, `{"edits":{}}`, `{"edits":[null]}`, `{"edits":[{}]}`,
		`{"edits":[{"old_string":"x","replace_all":"wrong"}]}`, `{"edits":[{"old_string":"x","unknown":true}]}`,
	} {
		if _, err := catalog.Freeze(Invocation{Tool: tool.Name, Args: json.RawMessage(invalid)}); err == nil {
			t.Errorf("accepted invalid input %s", invalid)
		}
	}
}
