package local

import (
	"bytes"
	"encoding/json"
	"sort"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func remoteToolDefinition(bridge *RemoteBridge, tool string, advertised *protocol.ToolInfo) (executor.Tool, bool, error) {
	lookup := bridge.FindLocalTool
	if lookup == nil {
		lookup = executor.DefaultCatalog().Find
	}
	var local executor.Tool
	var known bool
	if tool != delegation.ToolName {
		local, known = lookup(tool)
	}
	if advertised == nil {
		if known {
			return local, true, nil
		}
		return executor.Tool{Name: tool}, false, nil
	}
	encoded, err := json.Marshal(advertised.Parameters)
	if err != nil {
		return executor.Tool{}, false, remoteexec.ErrDeviceContractChanged
	}
	if known {
		schema := local.SchemaParameters()
		localSchema, _ := json.Marshal(schema)
		if bytes.Equal(localSchema, encoded) {
			return local, true, nil
		}
		// 旧 Hand 的普通 read_file 与新增辅助读取前的契约兼容。
		if tool == "read_file" {
			delete(schema["properties"].(map[string]any), "workspace_instructions")
			legacySchema, _ := json.Marshal(schema)
			if bytes.Equal(legacySchema, encoded) {
				return local, true, nil
			}
		}
	}
	// 没有本地投影声明的远端字段需要用户审阅。
	schema, err := protocol.StrictDecode[advertisedObjectSchema](encoded)
	if err != nil {
		return executor.Tool{}, false, remoteexec.ErrDeviceContractChanged
	}
	parameters, err := schema.objectSchema()
	if err != nil {
		return executor.Tool{}, false, err
	}
	return executor.Tool{Name: tool, Parameters: parameters}, false, nil
}

type advertisedProperty struct {
	Type        string                  `json:"type"`
	Description string                  `json:"description"`
	Items       *advertisedObjectSchema `json:"items"`
}

type advertisedObjectSchema struct {
	Type       string                        `json:"type"`
	Properties map[string]advertisedProperty `json:"properties"`
	Required   []string                      `json:"required"`
}

func (s advertisedObjectSchema) objectSchema() (*executor.ObjectSchema, error) {
	if s.Type != "object" || s.Properties == nil {
		return nil, remoteexec.ErrDeviceContractChanged
	}
	parameters := &executor.ObjectSchema{Required: s.Required}
	for name, field := range s.Properties {
		switch field.Type {
		case "string", "boolean", "number", "integer", "object", "array":
		default:
			return nil, remoteexec.ErrDeviceContractChanged
		}
		property := executor.PropertySchema{
			Name: name, Type: field.Type, Description: field.Description, Review: executor.ReviewRequireUser,
		}
		if field.Items != nil {
			if field.Type != "array" {
				return nil, remoteexec.ErrDeviceContractChanged
			}
			items, err := field.Items.objectSchema()
			if err != nil {
				return nil, err
			}
			property.Items = items
		}
		parameters.Properties = append(parameters.Properties, property)
	}
	sort.Slice(parameters.Properties, func(i, j int) bool { return parameters.Properties[i].Name < parameters.Properties[j].Name })
	for _, name := range s.Required {
		if _, exists := s.Properties[name]; !exists {
			return nil, remoteexec.ErrDeviceContractChanged
		}
	}
	return parameters, nil
}
