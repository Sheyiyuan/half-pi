package modelregistry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestOfficialCatalogEmbeddedAndHotOverride(t *testing.T) {
	embedded := LoadOfficialCatalogFrom("")
	if err := protocol.ValidateFaceOfficialCatalog(embedded); err != nil {
		t.Fatal(err)
	}
	if embedded.UpdatedAt != "2026-12-09" || len(embedded.Providers) != 4 || len(embedded.Models) != 17 {
		t.Fatalf("unexpected preset catalog: %s, %d providers, %d models", embedded.UpdatedAt, len(embedded.Providers), len(embedded.Models))
	}
	index := slices.IndexFunc(embedded.Models, func(m protocol.FaceOfficialModelPreset) bool { return m.ID == "deepseek-flash" })
	if index < 0 || embedded.Models[index].ContextWindow != 1000000 || embedded.Models[index].MaxTokens != 393216 {
		t.Fatal("incorrect embedded DeepSeek Flash limits")
	}
	proIndex := slices.IndexFunc(embedded.Models, func(m protocol.FaceOfficialModelPreset) bool { return m.ID == "deepseek-v4-pro" })
	if proIndex < 0 || embedded.Models[proIndex].ContextWindow != 1000000 || embedded.Models[proIndex].MaxTokens != 393216 {
		t.Fatal("incorrect embedded DeepSeek V4 Pro limits")
	}
	path := filepath.Join(t.TempDir(), "model_catalog.json")
	for i := range 2 {
		prior := LoadOfficialCatalogFrom("")
		prior.UpdatedAt = []string{"fixture-first", "fixture-second"}[i]
		data, err := json.Marshal(prior)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if got := LoadOfficialCatalogFrom(path); got.UpdatedAt != prior.UpdatedAt {
			t.Fatalf("hot override date = %q", got.UpdatedAt)
		}
	}
	for _, invalid := range [][]byte{[]byte(`{"updated_at":"invalid","providers":[],"models":[]}`),
		[]byte(`{"updated_at":`), make([]byte, officialCatalogLimit+1)} {
		if err := os.WriteFile(path, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if got := LoadOfficialCatalogFrom(path); !reflect.DeepEqual(got, embedded) {
			t.Fatal("invalid override did not restore the embedded catalog")
		}
	}
	embedded.Models[index].ContextWindowOptions[0] = 1
	if got := LoadOfficialCatalogFrom("").Models[index].ContextWindowOptions[0]; got != 65536 {
		t.Fatalf("embedded presets shared mutable memory: %d", got)
	}
}
