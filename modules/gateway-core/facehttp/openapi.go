package facehttp

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

var commandPayloads = map[string]any{
	protocol.TypeFaceProjectList:   protocol.FaceProjectList{},
	protocol.TypeFaceProjectUpsert: protocol.FaceProjectUpsert{},
	protocol.TypeFaceProjectDelete: protocol.FaceProjectDelete{},
	protocol.TypeFaceSettingsGet:   protocol.FaceSettingsGet{},
	protocol.TypeFaceSettingsSet:   protocol.FaceSettingsSet{},

	protocol.TypeFaceModelList:               protocol.FaceModelList{},
	protocol.TypeFaceProviderUpsert:          protocol.FaceProviderUpsert{},
	protocol.TypeFaceProviderDelete:          protocol.FaceProviderDelete{},
	protocol.TypeFaceProviderTest:            protocol.FaceProviderTest{},
	protocol.TypeFaceProviderModels:          protocol.FaceProviderModels{},
	protocol.TypeFaceModelUpsert:             protocol.FaceModelUpsert{},
	protocol.TypeFaceModelDelete:             protocol.FaceModelDelete{},
	protocol.TypeFaceModelDefaultSet:         protocol.FaceModelDefaultSet{},
	protocol.TypeFaceConversationSettingsSet: protocol.FaceConversationSettingsSet{},

	protocol.TypeFaceApprovalResolve:         protocol.FaceApprovalResolve{},
	protocol.TypeFaceCapabilitiesGet:         protocol.FaceCapabilitiesGet{},
	protocol.TypeFaceChat:                    protocol.FaceChat{},
	protocol.TypeFaceChatSteer:               protocol.FaceChatSteer{},
	protocol.TypeFaceChatCancel:              protocol.FaceChatCancel{},
	protocol.TypeFaceChatReceiptGet:          protocol.FaceChatReceiptGet{},
	protocol.TypeFaceChatStreamGet:           protocol.FaceChatStreamGet{},
	protocol.TypeFaceCompactStatus:           protocol.FaceCompactStatusGet{},
	protocol.TypeFaceConversationCompact:     protocol.FaceConversationCompact{},
	protocol.TypeFaceConversationCreate:      protocol.FaceConversationCreate{},
	protocol.TypeFaceConversationList:        protocol.FaceConversationList{},
	protocol.TypeFaceConversationMessages:    protocol.FaceConversationMessages{},
	protocol.TypeFaceConversationRename:      protocol.FaceConversationRename{},
	protocol.TypeFaceConversationSnapshot:    protocol.FaceConversationSnapshot{},
	protocol.TypeFaceConversationToolHistory: protocol.FaceConversationToolHistory{},
	protocol.TypeFaceDelegationCancel:        protocol.FaceDelegationCancel{},
	protocol.TypeFaceDelegationGet:           protocol.FaceDelegationGet{},
	protocol.TypeFaceDelegationList:          protocol.FaceDelegationList{},
	protocol.TypeFaceHandGet:                 protocol.FaceHandGet{},
	protocol.TypeFaceHandList:                protocol.FaceHandList{},
	protocol.TypeFaceHandSelect:              protocol.FaceHandSelect{},
	protocol.TypeFacePathComplete:            protocol.FacePathComplete{},
	protocol.TypeFaceReportList:              protocol.FaceReportList{},
	protocol.TypeFaceRuleAnalysisSet:         protocol.FaceRuleAnalysisSet{},
	protocol.TypeFaceRunCancel:               protocol.FaceRunCancel{},
	protocol.TypeFaceRunGet:                  protocol.FaceRunGet{},
	protocol.TypeFaceSkillList:               protocol.FaceSkillList{},
	protocol.TypeFaceSubscribe:               protocol.FaceSubscribe{},
	protocol.TypeFaceTaskCancel:              protocol.FaceTaskCancel{},
	protocol.TypeFaceTaskGet:                 protocol.FaceTaskGet{},
	protocol.TypeFaceTaskList:                protocol.FaceTaskList{},
	protocol.TypeFaceTaskLog:                 protocol.FaceTaskLog{},
	protocol.TypeFaceTaskResult:              protocol.FaceTaskResult{},
	protocol.TypeFaceToolOutputList:          protocol.FaceToolOutputList{},
	protocol.TypeFaceToolOutputRead:          protocol.FaceToolOutputRead{},
	protocol.TypeFaceWorkCancel:              protocol.FaceWorkControl{},
	protocol.TypeFaceWorkCreate:              protocol.FaceWorkCreate{},
	protocol.TypeFaceWorkGet:                 protocol.FaceWorkGet{},
	protocol.TypeFaceWorkList:                protocol.FaceWorkList{},
	protocol.TypeFaceWorkResume:              protocol.FaceWorkControl{},
	protocol.TypeFaceWorkTakeover:            protocol.FaceWorkControl{},
}

var commandResultPayloads = map[string]any{
	protocol.TypeFaceChatSteer:     protocol.FaceChatSteerResult{},
	protocol.TypeFaceProjectList:   protocol.FaceProjectListResult{},
	protocol.TypeFaceProjectUpsert: protocol.FaceProject{},
	protocol.TypeFaceProjectDelete: struct{}{},
	protocol.TypeFaceSettingsGet:   protocol.FaceSettingsResult{},
	protocol.TypeFaceSettingsSet:   protocol.FaceSettingsResult{},

	protocol.TypeFaceModelList:               protocol.FaceModelListResult{},
	protocol.TypeFaceProviderUpsert:          protocol.FaceProviderView{},
	protocol.TypeFaceProviderDelete:          struct{}{},
	protocol.TypeFaceProviderTest:            protocol.FaceProviderTestResult{},
	protocol.TypeFaceProviderModels:          protocol.FaceProviderModelsResult{},
	protocol.TypeFaceModelUpsert:             protocol.FaceModelView{},
	protocol.TypeFaceModelDelete:             struct{}{},
	protocol.TypeFaceModelDefaultSet:         protocol.FaceModelView{},
	protocol.TypeFaceConversationSettingsSet: protocol.FaceConversationSettingsResult{},
}

var eventPayloads = map[string]any{
	protocol.TypeRegistered:           Session{},
	protocol.TypeFaceAccepted:         protocol.FaceAccepted{},
	protocol.TypeFaceResult:           protocol.FaceResult{},
	protocol.TypeFaceError:            protocol.FaceError{},
	protocol.TypeFaceSnapshot:         protocol.FaceSnapshot{},
	protocol.TypeFaceEvent:            protocol.FaceEvent{},
	protocol.TypeFaceChatDelta:        protocol.FaceChatDelta{},
	protocol.TypeFaceChatStreamEnd:    protocol.FaceChatStreamEnd{},
	protocol.TypeFaceRunProgress:      protocol.FaceRunProgress{},
	protocol.TypeFaceChatToolProgress: protocol.FaceChatToolProgress{},
}

type object = map[string]any

var describeAPI = sync.OnceValue(func() []byte {
	paths := object{
		EventsPath: object{"get": eventOperation()},
		OpenAPIPath: object{"get": object{
			"operationId": "openapi",
			"summary":     "Read the Face API description",
			"security":    []object{},
			"responses": object{"200": object{
				"description": "OpenAPI document",
				"content": object{"application/json": object{
					"schema": object{"type": "object"},
				}},
			}},
		}},
	}
	for typ, dto := range commandPayloads {
		path, ok := CommandPath(typ)
		if !ok {
			panic("OpenAPI references an unknown Face command: " + typ)
		}
		paths[path] = object{"post": commandOperation(typ, reflect.TypeOf(dto))}
	}
	value, err := json.MarshalIndent(object{
		"openapi": "3.1.0",
		"info": object{
			"title": "Half-Pi Face API", "version": "1.0.0",
			"description": "Open the authenticated event stream first. Submit JSON commands with its session identifier and correlate replies through request_id.",
		},
		"components": object{"securitySchemes": object{"faceBasic": object{
			"type": "http", "scheme": "basic",
			"description": "Use the Face label as the username and token.application_key as the password over verified HTTPS.",
		}}},
		"security": []object{{"faceBasic": []string{}}},
		"paths":    paths,
	}, "", "  ")
	if err != nil {
		panic(err)
	}
	return value
})

// OpenAPI 返回 Face HTTPS 路径、JSON 请求和 SSE 事件的数据契约。
func OpenAPI() []byte { return describeAPI() }

var domainEventPayloads = map[protocol.FaceEventType]any{
	protocol.FaceEventChatSteered: protocol.FaceChatSteered{},
}

func eventOperation() object {
	domainSchemas := make(object, len(domainEventPayloads))
	for name, payload := range domainEventPayloads {
		domainSchemas[string(name)] = jsonSchema(reflect.TypeOf(payload))
	}
	eventSchemas := make(object, len(eventPayloads))
	for name, payload := range eventPayloads {
		eventSchemas[name] = jsonSchema(reflect.TypeOf(payload))
	}
	return object{
		"operationId": "events",
		"summary":     "Open a principal-bound Server-Sent Events stream",
		"description": "The first event is registered. Send its session ID in the Half-Pi-Session-ID header of every command. After reconnect, restore state using snapshot, Chat receipt and durable reports.",
		"responses": object{
			"200": object{
				"description": "Open SSE stream. Each event has a named event field and a JSON data field.",
				"headers": object{SessionHeader: object{
					"description": "Opaque identifier of this authenticated stream.", "schema": object{"type": "string"},
				}},
				"content": object{EventStreamContentType: object{
					"schema": object{"type": "string"}, "x-sse-events": eventSchemas, "x-face-event-data": domainSchemas,
				}},
			},
			"401": object{"description": "Invalid or revoked Face credentials"},
			"409": object{"description": "An event stream is already connected for this Face label"},
			"503": object{"description": "Face gateway unavailable"},
		},
	}
}

func commandOperation(typ string, dto reflect.Type) object {
	schema := jsonSchema(dto)
	switch typ {
	case protocol.TypeFaceProviderUpsert:
		schema["properties"].(object)["api_key"].(object)["writeOnly"] = true
	case protocol.TypeFaceSettingsSet:
		schema["anyOf"] = []object{
			{"required": []string{"default_mode"}},
			{"required": []string{"review_model_id"}},
		}
	case protocol.TypeFaceWorkCreate, protocol.TypeFaceWorkGet, protocol.TypeFaceWorkList,
		protocol.TypeFaceWorkResume, protocol.TypeFaceWorkTakeover, protocol.TypeFaceWorkCancel:
		schema["required"] = append(schema["required"].([]string), "conversation_id")
	}
	operation := object{
		"operationId": typ,
		"parameters": []object{{
			"name": SessionHeader, "in": "header", "required": true, "schema": object{"type": "string"},
		}},
		"requestBody": object{
			"required": true,
			"content":  object{"application/json": object{"schema": schema}},
		},
		"responses": object{
			"202": object{"description": "Command passed to the authenticated gateway. Read application acceptance, response or rejection from SSE."},
			"400": object{"description": "Invalid request or session identifier"},
			"401": object{"description": "Invalid or revoked Face credentials, or a stream owned by another principal"},
			"409": object{"description": "The event stream closed while the command was being submitted"},
			"413": object{"description": "Request body exceeds the Face message limit"},
			"415": object{"description": "Request body is not application/json"},
			"503": object{"description": "The stream command queue is full"},
		},
	}
	if payload, ok := commandResultPayloads[typ]; ok {
		operation["x-face-result-data"] = jsonSchema(reflect.TypeOf(payload))
		switch typ {
		case protocol.TypeFaceChatSteer:
			operation["x-face-feature"] = protocol.FaceFeatureChatSteer
		case protocol.TypeFaceProjectList, protocol.TypeFaceProjectUpsert, protocol.TypeFaceProjectDelete:
			operation["x-face-feature"] = protocol.FaceFeatureProjects
		case protocol.TypeFaceSettingsGet, protocol.TypeFaceSettingsSet:
			operation["x-face-feature"] = protocol.FaceFeatureSettings
		default:
			operation["x-face-feature"] = protocol.FaceFeatureModels
		}
	}
	if typ == protocol.TypeFaceChatStreamGet {
		operation["x-face-result-data"] = jsonSchema(reflect.TypeFor[protocol.ChatStreamGetResult]())
	}
	return operation
}

func jsonSchema(typ reflect.Type) object {
	if typ == reflect.TypeFor[json.RawMessage]() {
		return object{}
	}
	if typ == reflect.TypeFor[time.Time]() {
		return object{"type": "string", "format": "date-time"}
	}
	switch typ.Kind() {
	case reflect.Pointer:
		return jsonSchema(typ.Elem())
	case reflect.String:
		return object{"type": "string"}
	case reflect.Bool:
		return object{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return object{"type": "integer"}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return object{"type": "integer", "minimum": 0}
	case reflect.Float32, reflect.Float64:
		return object{"type": "number"}
	case reflect.Slice, reflect.Array:
		return object{"type": "array", "items": jsonSchema(typ.Elem())}
	case reflect.Map:
		return object{"type": "object", "additionalProperties": jsonSchema(typ.Elem())}
	case reflect.Struct:
		properties := make(object)
		var required []string
		collectJSONFields(typ, properties, &required)
		out := object{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) != 0 {
			out["required"] = required
		}
		return out
	default:
		return object{}
	}
}

func collectJSONFields(typ reflect.Type, properties object, required *[]string) {
	for index := range typ.NumField() {
		field := typ.Field(index)
		if !field.IsExported() {
			continue
		}
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct {
			collectJSONFields(field.Type, properties, required)
			continue
		}
		if name == "" {
			name = field.Name
		}
		schema := jsonSchema(field.Type)
		switch typ {
		case reflect.TypeFor[protocol.FaceProviderModelsResult]():
			if name == "models" {
				schema["maxItems"] = protocol.MaxFaceProviderDiscoveredModels
			}
		case reflect.TypeFor[protocol.FaceModelUpsert](), reflect.TypeFor[protocol.FaceModelView](), reflect.TypeFor[protocol.FaceDiscoveredModel]():
			switch name {
			case "default_reasoning_effort":
				schema["enum"] = []string{"", "none", "low", "medium", "high", "xhigh", "max"}
			case "context_window_options":
				schema["maxItems"], schema["uniqueItems"] = 16, true
				schema["items"].(object)["minimum"] = 1
			}
		}
		properties[name] = schema
		if !strings.Contains(options, "omitempty") {
			*required = append(*required, name)
		}
	}
}
