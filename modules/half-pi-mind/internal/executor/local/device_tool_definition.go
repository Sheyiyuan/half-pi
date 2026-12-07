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
		localSchema, _ := json.Marshal(local.SchemaParameters())
		if bytes.Equal(localSchema, encoded) {
			return local, true, nil
		}
	}
	// Hand 当前公开 ObjectSchema 的受限子集。没有本地投影声明的远端字段交给用户审阅。
	type property struct {
		Type        string `json:"type"`
		Description string `json:"description"`
	}
	type advertisedSchema struct {
		Type       string              `json:"type"`
		Properties map[string]property `json:"properties"`
		Required   []string            `json:"required"`
	}
	schema, err := protocol.StrictDecode[advertisedSchema](encoded)
	if err != nil || schema.Type != "object" || schema.Properties == nil {
		return executor.Tool{}, false, remoteexec.ErrDeviceContractChanged
	}
	parameters := &executor.ObjectSchema{Required: schema.Required}
	for name, field := range schema.Properties {
		switch field.Type {
		case "string", "boolean", "number", "integer", "object", "array":
		default:
			return executor.Tool{}, false, remoteexec.ErrDeviceContractChanged
		}
		parameters.Properties = append(parameters.Properties, executor.PropertySchema{
			Name: name, Type: field.Type, Description: field.Description, Review: executor.ReviewRequireUser,
		})
	}
	sort.Slice(parameters.Properties, func(i, j int) bool { return parameters.Properties[i].Name < parameters.Properties[j].Name })
	for _, name := range schema.Required {
		if _, exists := schema.Properties[name]; !exists {
			return executor.Tool{}, false, remoteexec.ErrDeviceContractChanged
		}
	}
	return executor.Tool{Name: tool, Parameters: parameters}, false, nil
}
