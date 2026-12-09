package store

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestDeepSeekFlashMigrationRepairsOnlyMisSeededWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.db")
	db, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	provider := LLMProvider{Name: "deepseek", Adapter: "deepseek", BaseURL: "https://api.deepseek.com"}
	oldOptions := []int{65536, 131072, 262144, 384000}
	models := []protocol.FaceModelView{
		{ID: "deepseek-flash", Name: "deepseek-flash", ContextWindow: 384000, ContextWindowOptions: oldOptions, IsDefault: true},
		{ID: "ds-v4-flash", Name: "deepseek-v4-flash", ContextWindow: 384000},
		{ID: "custom-flash", Name: "deepseek-flash", ContextWindow: 240000, ContextWindowOptions: []int{240000}},
		{ID: "other", Name: "other", ContextWindow: 384000, ContextWindowOptions: oldOptions},
		{ID: "deepseek-v4-flash", Name: "deepseek-flash", ContextWindow: 384000, ContextWindowOptions: []int{120000, 384000}},
	}
	for i := range models {
		models[i].Provider = provider.Name
	}
	if err := db.SeedLLMModels(t.Context(), []LLMProvider{provider}, models); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.migrateLLMModelOptions(); err != nil {
		t.Fatal(err)
	}
	catalog, err := reopened.FaceModelCatalog(t.Context())
	if err != nil || len(catalog.Models) != len(models) {
		t.Fatalf("catalog: %+v, %v", catalog, err)
	}
	newOptions := []int{65536, 131072, 262144, 512000, 1000000}
	for _, got := range catalog.Models {
		var wantWindow int
		var wantOptions []int
		switch got.ID {
		case "deepseek-flash", "ds-v4-flash":
			wantWindow, wantOptions = 1000000, newOptions
		case "deepseek-v4-flash":
			wantWindow, wantOptions = 1000000, []int{120000, 384000}
		case "custom-flash":
			wantWindow, wantOptions = 240000, []int{240000}
		case "other":
			wantWindow, wantOptions = 384000, oldOptions
		}
		if got.ContextWindow != wantWindow || !slices.Equal(got.ContextWindowOptions, wantOptions) {
			t.Errorf("%s window/options = %d/%v, want %d/%v", got.ID, got.ContextWindow, got.ContextWindowOptions, wantWindow, wantOptions)
		}
	}
}
