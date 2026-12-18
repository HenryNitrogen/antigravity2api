package adapter

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"antigravity2api/pkg/config"
)

func TestConvertRequest_WithToolsAndResponses(t *testing.T) {
	req := &ChatCompletionRequest{
		Model: "gemini-3.8-flash",
		Messages: []ChatMessage{
			{
				Role:    "system",
				Content: "You are a helpful assistant.",
			},
			{
				Role:    "user",
				Content: "What is the weather in Tokyo?",
			},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{
					{
						ID:   "call_12345",
						Type: "function",
						Function: FunctionCallData{
							Name:      "get_weather",
							Arguments: `{"location":"Tokyo"}`,
						},
					},
				},
			},
			{
				Role:       "tool",
				ToolCallID: "call_12345",
				Content:    `{"temperature":"22C","condition":"Sunny"}`,
			},
		},
		Tools: []Tool{
			{
				Type: "function",
				Function: FunctionPayload{
					Name:        "get_weather",
					Description: "Get the current weather",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"location": map[string]any{
								"type": "string",
							},
						},
					},
				},
			},
		},
	}

	inner, err := ConvertRequest(req)
	if err != nil {
		t.Fatalf("ConvertRequest failed: %v", err)
	}

	// 1. Verify system instruction
	if inner.SystemInstruction == nil || len(inner.SystemInstruction.Parts) == 0 {
		t.Errorf("expected SystemInstruction, got nil")
	} else if inner.SystemInstruction.Parts[0].Text != "You are a helpful assistant." {
		t.Errorf("unexpected SystemInstruction text: %s", inner.SystemInstruction.Parts[0].Text)
	}

	// 2. Verify tools mapping
	if len(inner.Tools) != 1 || len(inner.Tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("expected 1 function declaration, got %v", inner.Tools)
	}
	fn := inner.Tools[0].FunctionDeclarations[0]
	if fn.Name != "get_weather" {
		t.Errorf("expected function name get_weather, got %s", fn.Name)
	}
	if inner.ToolConfig == nil || inner.ToolConfig.FunctionCallingConfig.Mode != "AUTO" {
		t.Errorf("expected ToolConfig AUTO, got %v", inner.ToolConfig)
	}

	// 3. Verify messages conversion
	if len(inner.Contents) != 3 {
		t.Fatalf("expected 3 contents (user, model, user/tool_resp), got %d", len(inner.Contents))
	}

	// Content 0: user text
	if inner.Contents[0].Role != "user" || inner.Contents[0].Parts[0].Text != "What is the weather in Tokyo?" {
		t.Errorf("unexpected content 0: %+v", inner.Contents[0])
	}

	// Content 1: assistant function call
	if inner.Contents[1].Role != "model" {
		t.Errorf("unexpected content 1 role: %s", inner.Contents[1].Role)
	}
	fcPart := inner.Contents[1].Parts[0].FunctionCall
	if fcPart == nil || fcPart.Name != "get_weather" || fcPart.ID != "call_12345" {
		t.Errorf("unexpected function call part: %+v", fcPart)
	}
	if loc, ok := fcPart.Args["location"].(string); !ok || loc != "Tokyo" {
		t.Errorf("unexpected function call args: %+v", fcPart.Args)
	}

	// Content 2: tool response
	if inner.Contents[2].Role != "user" {
		t.Errorf("unexpected content 2 role: %s", inner.Contents[2].Role)
	}
	respPart := inner.Contents[2].Parts[0].FunctionResponse
	if respPart == nil || respPart.Name != "get_weather" || respPart.ID != "call_12345" {
		t.Errorf("unexpected function response part: %+v", respPart)
	}
	if cond, ok := respPart.Response["condition"].(string); !ok || cond != "Sunny" {
		t.Errorf("unexpected function response data: %+v", respPart.Response)
	}
}

func TestHandleNonStream_ToolCallResponse(t *testing.T) {
	mockJSON := `{
		"candidates": [
			{
				"content": {
					"role": "model",
					"parts": [
						{
							"thought": true,
							"text": "The user is asking about the weather. Let me call get_weather."
						},
						{
							"functionCall": {
								"id": "call_tokyo_999",
								"name": "get_weather",
								"args": {
									"location": "Tokyo"
								}
							}
						}
					]
				},
				"finishReason": "STOP"
			}
		],
		"usageMetadata": {
			"promptTokenCount": 15,
			"candidatesTokenCount": 20,
			"totalTokenCount": 35
		}
	}`

	respRec := httptest.NewRecorder()
	respRec.Header().Set("Content-Type", "application/json")
	respRec.WriteHeader(200)
	_, _ = respRec.WriteString(mockJSON)
	httpResp := respRec.Result()

	cfg := &config.Config{
		ThinkingFormat: "reasoning_content",
	}

	chatResp, err := HandleNonStream(httpResp, "gemini-3.8-flash", cfg)
	if err != nil {
		t.Fatalf("HandleNonStream failed: %v", err)
	}

	if len(chatResp.Choices) != 1 {
		t.Fatalf("expected 1 choice, got %d", len(chatResp.Choices))
	}

	choice := chatResp.Choices[0]
	if choice.FinishReason == nil || *choice.FinishReason != "tool_calls" {
		t.Errorf("expected finish_reason 'tool_calls', got %v", choice.FinishReason)
	}

	if len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(choice.Message.ToolCalls))
	}

	tc := choice.Message.ToolCalls[0]
	if tc.ID != "call_tokyo_999" || tc.Function.Name != "get_weather" {
		t.Errorf("unexpected tool call: %+v", tc)
	}
	if !strings.Contains(tc.Function.Arguments, `"Tokyo"`) {
		t.Errorf("unexpected arguments: %s", tc.Function.Arguments)
	}
	if choice.Message.ReasoningContent != "The user is asking about the weather. Let me call get_weather." {
		t.Errorf("unexpected reasoning: %s", choice.Message.ReasoningContent)
	}
}

func TestForwardStream_ToolCallResponse(t *testing.T) {
	ssePayload := `data: {"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"Thinking..."}]}}]}

data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_abc","name":"calculator","args":{"expr":"2+2"}}}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}

data: [DONE]
`

	respRec := httptest.NewRecorder()
	respRec.Header().Set("Content-Type", "text/event-stream")
	respRec.WriteHeader(200)
	_, _ = respRec.WriteString(ssePayload)
	httpResp := respRec.Result()

	wRec := httptest.NewRecorder()
	cfg := &config.Config{
		ThinkingFormat: "reasoning_content",
	}

	_, _, err := ForwardStream(wRec, httpResp, "gemini-3.8-flash", cfg)
	if err != nil {
		t.Fatalf("ForwardStream failed: %v", err)
	}

	output := wRec.Body.String()
	if !strings.Contains(output, "calculator") {
		t.Errorf("expected output to contain 'calculator', got: %s", output)
	}
	if !strings.Contains(output, "tool_calls") {
		t.Errorf("expected output to contain finish_reason 'tool_calls', got: %s", output)
	}
	if !strings.Contains(output, "Thinking...") {
		t.Errorf("expected output to contain reasoning chunk, got: %s", output)
	}
}

func TestThoughtSignaturePreservation(t *testing.T) {
	fakeSig := "dummy_sig_12345"
	SaveThoughtSignature("call_test_1", "my_func", `{"param":"val"}`, fakeSig)

	retrieved := GetThoughtSignature("call_test_1", "my_func", `{"param":"val"}`)
	if retrieved != fakeSig {
		t.Errorf("expected signature %s, got %s", fakeSig, retrieved)
	}

	// Test fallback by name
	retrievedByName := GetThoughtSignature("different_id", "my_func", `{"param":"val"}`)
	if retrievedByName != fakeSig {
		t.Errorf("expected signature by name %s, got %s", fakeSig, retrievedByName)
	}
}

func TestCleanJSONSchema(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"title":                "ignored",
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"additionalProperties": false,
		"properties": map[string]any{
			"score": map[string]any{
				"type":             "integer",
				"exclusiveMinimum": 0,
				"exclusiveMaximum": 100,
				"minimum":          1,
				"maximum":          99,
			},
			"type": map[string]any{
				"type": "string",
			},
			"const": map[string]any{
				"type": "integer",
			},
			"choice": map[string]any{
				"type": []any{"string", "null"},
			},
			"metadata": map[string]any{
				"type":                 "object",
				"additionalProperties": true,
			},
			"tuple": map[string]any{
				"type": "array",
				"items": []any{
					map[string]any{"type": "string", "format": "date-time"},
					map[string]any{"type": "number"},
				},
			},
			"mode": map[string]any{
				"type": "string",
				"enum": []any{
					map[string]any{"type": "literal"},
				},
			},
		},
		"required": []any{"score"},
	}

	cleaned, ok := cleanJSONSchema(schema).(map[string]any)
	if !ok {
		t.Fatalf("expected cleaned schema map, got %T", cleanJSONSchema(schema))
	}
	for _, forbidden := range []string{"title", "$schema", "additionalProperties"} {
		if _, exists := cleaned[forbidden]; exists {
			t.Errorf("expected %q to be dropped", forbidden)
		}
	}

	props, ok := cleaned["properties"].(map[string]any)
	if !ok {
		t.Fatalf("expected properties map, got %T", cleaned["properties"])
	}

	score, ok := props["score"].(map[string]any)
	if !ok {
		t.Fatalf("expected score schema map, got %T", props["score"])
	}
	for _, forbidden := range []string{"exclusiveMinimum", "exclusiveMaximum"} {
		if _, exists := score[forbidden]; exists {
			t.Errorf("expected %q to be dropped", forbidden)
		}
	}
	if score["minimum"] != 1 || score["maximum"] != 99 {
		t.Errorf("expected minimum/maximum preserved, got %+v", score)
	}

	typeProp, ok := props["type"].(map[string]any)
	if !ok || typeProp["type"] != "STRING" {
		t.Errorf("expected property named type to remain a schema, got %#v", props["type"])
	}
	constProp, ok := props["const"].(map[string]any)
	if !ok || constProp["type"] != "INTEGER" {
		t.Errorf("expected property named const to remain a schema, got %#v", props["const"])
	}

	choice, ok := props["choice"].(map[string]any)
	if !ok || choice["type"] != "STRING" || choice["nullable"] != true {
		t.Errorf("expected nullable string type, got %#v", props["choice"])
	}

	metadata, ok := props["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("expected metadata schema map, got %T", props["metadata"])
	}
	if _, exists := metadata["additionalProperties"]; exists {
		t.Errorf("expected nested additionalProperties to be dropped")
	}

	tuple, ok := props["tuple"].(map[string]any)
	if !ok {
		t.Fatalf("expected tuple schema map, got %T", props["tuple"])
	}
	items, ok := tuple["items"].(map[string]any)
	if !ok || items["type"] != "STRING" || items["format"] != nil {
		t.Errorf("expected tuple items normalized to single cleaned schema, got %#v", tuple["items"])
	}

	mode, ok := props["mode"].(map[string]any)
	if !ok {
		t.Fatalf("expected mode schema map, got %T", props["mode"])
	}
	enumValues, ok := mode["enum"].([]any)
	if !ok || len(enumValues) != 1 {
		t.Fatalf("expected enum preserved, got %#v", mode["enum"])
	}
	enumObj, ok := enumValues[0].(map[string]any)
	if !ok || enumObj["type"] != "literal" {
		t.Errorf("expected enum object values not to be schema-cleaned, got %#v", enumValues[0])
	}
}

func TestConvertRequest_DropsUnsupportedSchemaKeywords(t *testing.T) {
	req := &ChatCompletionRequest{
		Model: "gemini-3.8-flash",
		Messages: []ChatMessage{
			{Role: "user", Content: "test"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{
					{
						ID:   "call_empty_args",
						Type: "function",
						Function: FunctionCallData{
							Name:      "tool_empty",
							Arguments: `{}`,
						},
					},
				},
			},
		},
		Tools: []Tool{
			{
				Type: "function",
				Function: FunctionPayload{
					Name: "tool_empty",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"count": map[string]any{
								"type":             "integer",
								"exclusiveMinimum": 0,
							},
							"type": map[string]any{
								"type": "string",
							},
						},
					},
				},
			},
		},
	}

	inner, err := ConvertRequest(req)
	if err != nil {
		t.Fatalf("ConvertRequest failed: %v", err)
	}

	encoded, err := json.Marshal(inner)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	jsonStr := string(encoded)
	if strings.Contains(jsonStr, "exclusiveMinimum") {
		t.Errorf("expected exclusiveMinimum to be stripped: %s", jsonStr)
	}
	if !strings.Contains(jsonStr, `"args":{}`) {
		t.Errorf("expected empty tool call args serialized as {}: %s", jsonStr)
	}

	props, ok := inner.Tools[0].FunctionDeclarations[0].Parameters["properties"].(map[string]any)
	if !ok {
		t.Fatalf("expected properties map, got %#v", inner.Tools[0].FunctionDeclarations[0].Parameters)
	}
	typeProp, ok := props["type"].(map[string]any)
	if !ok || typeProp["type"] != "STRING" {
		t.Errorf("expected property named type preserved, got %#v", props["type"])
	}
}
