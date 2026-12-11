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
	protocol.TypeFaceArtifactList:            protocol.FaceArtifactList{},
	protocol.TypeFaceArtifactGet:             protocol.FaceArtifactGet{},
	protocol.TypeFaceArtifactDelete:          protocol.FaceArtifactDelete{},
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
	protocol.TypeFaceHandCredentialList:      protocol.FaceHandCredentialList{},
	protocol.TypeFaceHandAdd:                 protocol.FaceHandAdd{},
	protocol.TypeFaceHandRemove:              protocol.FaceHandRemove{},
	protocol.TypeFaceSecretList:              protocol.FaceSecretList{},
	protocol.TypeFaceSecretUpsert:            protocol.FaceSecretUpsert{},
	protocol.TypeFaceSecretVerify:            protocol.FaceSecretVerify{},
	protocol.TypeFaceSecretDelete:            protocol.FaceSecretDelete{},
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
	protocol.TypeFaceArtifactList:       protocol.FaceArtifactListResult{},
	protocol.TypeFaceArtifactGet:        protocol.FaceArtifactGetResult{},
	protocol.TypeFaceArtifactDelete:     protocol.FaceArtifactDeleteResult{},
	protocol.TypeFaceChatSteer:          protocol.FaceChatSteerResult{},
	protocol.TypeFaceProjectList:        protocol.FaceProjectListResult{},
	protocol.TypeFaceProjectUpsert:      protocol.FaceProject{},
	protocol.TypeFaceProjectDelete:      struct{}{},
	protocol.TypeFaceSettingsGet:        protocol.FaceSettingsResult{},
	protocol.TypeFaceSettingsSet:        protocol.FaceSettingsResult{},
	protocol.TypeFaceHandCredentialList: protocol.FaceHandCredentialListResult{},
	protocol.TypeFaceHandAdd:            protocol.FaceHandAddResult{},
	protocol.TypeFaceHandRemove:         protocol.FaceHandRemoveResult{},
	protocol.TypeFaceSecretList:         protocol.FaceSecretListResult{},
	protocol.TypeFaceSecretUpsert:       protocol.FaceSecretUpsertResult{},
	protocol.TypeFaceSecretVerify:       protocol.FaceSecretVerifyResult{},
	protocol.TypeFaceSecretDelete:       protocol.FaceSecretDeleteResult{},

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
		EventsPath:              object{"get": eventOperation()},
		ArtifactUploadPath:      object{"post": artifactUploadOperation()},
		ArtifactDownloadPattern: object{"get": artifactDownloadOperation()},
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
		"components": object{"securitySchemes": object{
			"faceBearer": object{
				"type": "http", "scheme": "bearer",
				"description": "Send the Face token in the Authorization header over verified HTTPS.",
			},
			"faceBasic": object{
				"type": "http", "scheme": "basic",
				"description": "Legacy clients may use the Face label as the username and token.application_key as the password over verified HTTPS.",
			},
		}},
		"security": []object{{"faceBearer": []string{}}, {"faceBasic": []string{}}},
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
	protocol.FaceEventChatSteered:   protocol.FaceChatSteered{},
	protocol.FaceEventArtifactReady: protocol.FaceArtifactReadyEventData{},
}

func eventOperation() object {
	domainSchemas := make(object, len(domainEventPayloads))
	for name, payload := range domainEventPayloads {
		schema := jsonSchema(reflect.TypeOf(payload))
		if name == protocol.FaceEventArtifactReady {
			schema["description"] = "Published after commit to subscribers with artifacts.v1, face:sessions:read and access to the owning conversation."
		}
		domainSchemas[string(name)] = schema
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

func artifactDownloadOperation() object {
	content := object{}
	for _, media := range []string{"application/octet-stream", "image/png", "image/jpeg", "image/webp", "image/gif"} {
		content[media] = object{"schema": object{"type": "string", "format": "binary"}}
	}
	headers := object{
		"Content-Disposition":     object{"schema": object{"type": "string"}, "description": "Attachment filename with an ASCII fallback and RFC 5987 parameter."},
		"Content-Length":          object{"schema": object{"type": "integer", "minimum": 0}},
		"X-Content-Type-Options":  object{"schema": object{"type": "string", "const": "nosniff"}},
		"Content-Security-Policy": object{"schema": object{"type": "string", "const": "default-src 'none'; sandbox"}},
		"Cache-Control":           object{"schema": object{"type": "string", "const": "private, no-store"}},
		"ETag":                    object{"schema": object{"type": "string"}, "description": "Quoted SHA-256 digest of the complete artifact."},
		"X-Artifact-SHA256":       object{"schema": object{"type": "string"}, "description": "Lowercase SHA-256 digest of the complete artifact."},
	}
	rangeHeaders := make(object, len(headers)+1)
	for name, schema := range headers {
		rangeHeaders[name] = schema
	}
	rangeHeaders["Content-Range"] = object{"schema": object{"type": "string"}}
	return object{
		"operationId":    "artifact.download",
		"summary":        "Download a committed conversation artifact",
		"description":    "Requires an active Face credential with face:sessions:read and access to the artifact's owning conversation. Query parameters are rejected.",
		"x-face-feature": protocol.FaceFeatureArtifacts,
		"x-face-scope":   protocol.FaceArtifactScope,
		"parameters": []object{
			{"name": "artifact_id", "in": "path", "required": true, "schema": object{"type": "string"}},
			{"name": "Range", "in": "header", "schema": object{"type": "string"}},
		},
		"responses": object{
			"200": object{"description": "Artifact bytes", "content": content, "headers": headers},
			"206": object{"description": "Partial artifact bytes", "content": content, "headers": rangeHeaders},
			"400": object{"description": "Invalid artifact ID or unexpected query parameters"},
			"401": object{"description": "Invalid or revoked Face credentials"},
			"403": object{"description": "The principal lacks the required scope or conversation access"},
			"404": object{"description": "Artifact unavailable to this principal"},
			"410": object{"description": "Artifact expired or deleted"},
			"416": object{"description": "Requested range cannot be satisfied"},
		},
	}
}

func artifactUploadOperation() object {
	binary := object{"type": "string", "format": "binary"}
	return object{
		"operationId":    "artifact.upload",
		"summary":        "Upload a file to a conversation",
		"description":    "Requires an active Face credential with both scopes and access to the conversation. The file limit is advertised by capabilities. Query parameters are rejected.",
		"x-face-feature": protocol.FaceFeatureArtifacts,
		"x-face-scopes":  []protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsWrite},
		"parameters": []object{
			{"name": ArtifactConversationIDHeader, "in": "header", "schema": object{"type": "string"}, "description": "Required for application/octet-stream."},
			{"name": ArtifactFilenameHeader, "in": "header", "schema": object{"type": "string"}, "description": "Required for application/octet-stream."},
		},
		"requestBody": object{
			"required": true,
			"content": object{
				"application/octet-stream": object{"schema": binary},
				"multipart/form-data": object{"schema": object{
					"type": "object", "required": []string{"conversation_id", "file"}, "additionalProperties": false,
					"properties": object{"conversation_id": object{"type": "string"}, "file": binary},
				}},
			},
		},
		"responses": object{
			"201": object{"description": "Committed artifact metadata", "content": object{
				"application/json": object{"schema": jsonSchema(reflect.TypeFor[protocol.ArtifactRef]())},
			}},
			"400": object{"description": "Invalid upload or unexpected query parameters"},
			"401": object{"description": "Invalid or revoked Face credentials"},
			"403": object{"description": "The principal lacks a required scope"},
			"404": object{"description": "Conversation unavailable to this principal"},
			"413": object{"description": "Upload exceeds a file or storage limit"},
			"415": object{"description": "Unsupported upload media type"},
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
	case protocol.TypeFaceHandRemove:
		schema["anyOf"] = []object{
			{"required": []string{"id"}},
			{"required": []string{"label"}},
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
		case protocol.TypeFaceArtifactList, protocol.TypeFaceArtifactGet, protocol.TypeFaceArtifactDelete:
			operation["x-face-feature"] = protocol.FaceFeatureArtifacts
			operation["x-face-scope"] = protocol.FaceArtifactScope
			operation["description"] = "Requires face:sessions:read and access to the owning conversation."
		case protocol.TypeFaceProjectList, protocol.TypeFaceProjectUpsert, protocol.TypeFaceProjectDelete:
			operation["x-face-feature"] = protocol.FaceFeatureProjects
		case protocol.TypeFaceSettingsGet, protocol.TypeFaceSettingsSet:
			operation["x-face-feature"] = protocol.FaceFeatureSettings
		case protocol.TypeFaceHandCredentialList, protocol.TypeFaceHandAdd, protocol.TypeFaceHandRemove:
			operation["x-face-feature"] = protocol.FaceFeatureHandsManage
			operation["x-face-scope"] = protocol.FaceScopeHandsManage
		case protocol.TypeFaceSecretList, protocol.TypeFaceSecretUpsert, protocol.TypeFaceSecretVerify, protocol.TypeFaceSecretDelete:
			operation["x-face-feature"] = protocol.FaceFeatureSecrets
			operation["x-face-scope"] = protocol.FaceScopeSecretsManage
		default:
			operation["x-face-feature"] = protocol.FaceFeatureModels
		}
	}
	if typ == protocol.TypeFaceChatStreamGet {
		operation["x-face-result-data"] = jsonSchema(reflect.TypeFor[protocol.ChatStreamGetResult]())
	}
	if typ == protocol.TypeFaceCapabilitiesGet {
		operation["x-face-result-data"] = jsonSchema(reflect.TypeFor[protocol.FaceCapabilitiesResult]())
	}
	if typ == protocol.TypeFaceHandList {
		operation["x-face-result-data"] = jsonSchema(reflect.TypeFor[protocol.HandListResult]())
	}
	if typ == protocol.TypeFaceHandGet {
		operation["x-face-result-data"] = jsonSchema(reflect.TypeFor[protocol.HandGetResult]())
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
	switch typ {
	case reflect.TypeFor[protocol.ArtifactDirection]():
		return object{"type": "string", "enum": []protocol.ArtifactDirection{protocol.ArtifactHandToFace, protocol.ArtifactFaceToHand}}
	case reflect.TypeFor[protocol.ArtifactStatus]():
		return object{"type": "string", "enum": []protocol.ArtifactStatus{protocol.ArtifactReady, protocol.ArtifactExpired, protocol.ArtifactDeleted}}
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
		if typ.Elem().Kind() == reflect.Interface {
			return object{"type": "object", "additionalProperties": true}
		}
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
		case reflect.TypeFor[protocol.FaceChat]():
			if name == "artifact_ids" {
				schema["maxItems"], schema["uniqueItems"] = protocol.MaxFaceChatArtifactIDs, true
				schema["items"].(object)["pattern"] = "^art_[A-Za-z0-9]+$"
				schema["items"].(object)["maxLength"] = protocol.MaxArtifactIDBytes
				schema["description"] = "Ready upload identifiers owned by the conversation. Only metadata is supplied to the model."
			}
		case reflect.TypeFor[protocol.ArtifactRef]():
			switch name {
			case "created_at", "expires_at":
				schema["format"] = "date-time"
			case "size_bytes":
				schema["minimum"] = 0
			}
		case reflect.TypeFor[protocol.FaceArtifactList]():
			if name == "limit" {
				schema["minimum"], schema["maximum"] = 0, protocol.MaxFaceArtifactListLimit
			}
		case reflect.TypeFor[protocol.FaceArtifactListResult]():
			if name == "artifacts" {
				schema["maxItems"] = protocol.MaxFaceArtifactListLimit
			}
		case reflect.TypeFor[protocol.FaceArtifactDeleteResult]():
			if name == "status" {
				schema["enum"] = []protocol.ArtifactStatus{protocol.ArtifactDeleted}
			}
		case reflect.TypeFor[protocol.FaceProtocolLimits]():
			if name == "max_artifact_bytes" {
				schema["minimum"] = 1
			}
		case reflect.TypeFor[protocol.FaceProviderModelsResult]():
			if name == "models" {
				schema["maxItems"] = protocol.MaxFaceProviderDiscoveredModels
			}
		case reflect.TypeFor[protocol.SandboxInfo]():
			switch name {
			case "mode":
				schema["enum"] = []string{"auto", "read-only", "workspace-write", "danger-full-access"}
			case "backend":
				schema["enum"] = []string{"bwrap", "seatbelt", "none"}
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
