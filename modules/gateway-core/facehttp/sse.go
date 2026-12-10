package facehttp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// WriteEvent 编码一条带类型和 JSON payload 的 SSE 事件。
func WriteEvent(out io.Writer, typ string, payload json.RawMessage) error {
	if !validEventType(typ) {
		return fmt.Errorf("unsupported Face SSE event type")
	}
	if len(payload) > MaxPayloadBytes {
		return fmt.Errorf("Face SSE payload exceeds %d bytes", MaxPayloadBytes)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, payload); err != nil {
		return fmt.Errorf("encode Face SSE payload: %w", err)
	}
	_, err := fmt.Fprintf(out, "event: %s\ndata: %s\n\n", typ, compact.Bytes())
	return err
}

// EventReader 从单条连接读取有界的 Face SSE 事件。
type EventReader struct {
	scanner *bufio.Scanner
}

// NewEventReader 创建 Face SSE 事件读取器。
func NewEventReader(input io.Reader) *EventReader {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), MaxPayloadBytes+64)
	return &EventReader{scanner: scanner}
}

// Read 返回下一条 Face SSE 事件的类型和 JSON payload。
func (reader *EventReader) Read() (string, json.RawMessage, error) {
	var typ string
	var data []byte
	var hasData bool
	for reader.scanner.Scan() {
		line := reader.scanner.Bytes()
		if len(line) == 0 {
			if hasData {
				if !validEventType(typ) || !json.Valid(data) {
					return "", nil, fmt.Errorf("invalid Face SSE event")
				}
				return typ, data, nil
			}
			typ = ""
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			typ = string(value)
		case "data":
			if hasData {
				data = append(data, '\n')
			}
			if len(data)+len(value) > MaxPayloadBytes {
				return "", nil, fmt.Errorf("Face SSE payload exceeds %d bytes", MaxPayloadBytes)
			}
			data = append(data, value...)
			hasData = true
		}
	}
	if err := reader.scanner.Err(); err != nil {
		return "", nil, fmt.Errorf("read Face SSE: %w", err)
	}
	return "", nil, io.EOF
}

func validEventType(typ string) bool {
	// 领域事件（例如 artifact.ready）由 face.event 统一承载。
	return typ == protocol.TypeRegistered || protocol.IsFaceServerMessageType(typ)
}
