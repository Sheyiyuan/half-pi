package modelregistry

import (
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// SupportsVision 判断模型是否支持原生图片输入。
// 当模型显式声明了 capabilities 时以声明为准；未声明时按已知多模态模型族推断。
func SupportsVision(model protocol.FaceModelView) bool {
	if len(model.Capabilities) > 0 {
		for _, cap := range model.Capabilities {
			if strings.EqualFold(strings.TrimSpace(cap), "vision") {
				return true
			}
		}
		return false
	}
	return isKnownVisionModel(model.Name) || isKnownVisionModel(model.ID)
}

func isKnownVisionModel(raw string) bool {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return false
	}
	if idx := strings.LastIndex(name, "/"); idx >= 0 && idx+1 < len(name) {
		name = name[idx+1:]
	}
	for _, prefix := range []string{
		"claude-3", "claude-4", "claude-5",
		"claude-opus-", "claude-sonnet-", "claude-haiku-", "claude-fable-",
		"gemini-",
		"gpt-4o", "gpt-4.1", "gpt-4.5", "gpt-4-turbo", "gpt-4-vision",
		"gpt-5", "gpt-6",
		"o1-2", "o1-pro", "o3", "o4",
		"deepseek-v4", "deepseek-flash", "deepseek-vl",
		"qwen-vl", "qwen2-vl", "qwen2.5-vl", "qwen3-vl",
		"glm-4v", "llama-4", "pixtral",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return name == "o1"
}
