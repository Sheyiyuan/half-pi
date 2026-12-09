package modelregistry

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/setup"
)

//go:embed official_catalog.json
var officialCatalogJSON []byte

const officialCatalogLimit = 1 << 20

// LoadOfficialCatalog 读取 Mind 数据目录中的实时预设覆盖，失败时使用内嵌目录。
func LoadOfficialCatalog() protocol.FaceOfficialCatalog {
	env, err := setup.Resolve()
	if err != nil {
		return LoadOfficialCatalogFrom("")
	}
	return LoadOfficialCatalogFrom(filepath.Join(env.HomeDir, "model_catalog.json"))
}

// LoadOfficialCatalogFrom 读取指定的预设覆盖，返回独立的目录数据。
func LoadOfficialCatalogFrom(overridePath string) protocol.FaceOfficialCatalog {
	if overridePath != "" {
		if catalog, ok := readOfficialCatalogOverride(overridePath); ok {
			return catalog
		}
	}
	catalog, ok := decodeOfficialCatalog(officialCatalogJSON)
	if !ok {
		panic("invalid embedded official model catalog")
	}
	return catalog
}

func readOfficialCatalogOverride(path string) (protocol.FaceOfficialCatalog, bool) {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > officialCatalogLimit {
		return protocol.FaceOfficialCatalog{}, false
	}
	file, err := os.Open(path)
	if err != nil {
		return protocol.FaceOfficialCatalog{}, false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, officialCatalogLimit+1))
	if err != nil || len(data) > officialCatalogLimit {
		return protocol.FaceOfficialCatalog{}, false
	}
	return decodeOfficialCatalog(data)
}

func decodeOfficialCatalog(data []byte) (protocol.FaceOfficialCatalog, bool) {
	var catalog protocol.FaceOfficialCatalog
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&catalog); err != nil || decoder.Decode(new(struct{})) != io.EOF {
		return catalog, false
	}
	return catalog, len(catalog.Providers) > 0 && len(catalog.Models) > 0 && protocol.ValidateFaceOfficialCatalog(catalog) == nil
}
