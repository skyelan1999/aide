package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"strings"
)

// The headless contract intentionally supports a small, auditable JSON Schema
// subset instead of accepting keywords that the executor does not enforce.
func decodeStructuredJSON(raw string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("包含多个 JSON 值")
		}
		return nil, err
	}
	return value, nil
}

func validateStructuredOutputSchema(raw json.RawMessage) error {
	if len(raw) == 0 || len(raw) > 64<<10 {
		return errors.New("outputSchema 必须为 1 字节–64 KiB 的 JSON Schema")
	}
	schema, err := decodeStructuredJSON(string(raw))
	if err != nil {
		return fmt.Errorf("outputSchema JSON 无效：%w", err)
	}
	return validateOutputSchemaNode(schema, "$")
}

func validateOutputSchemaNode(value any, at string) error {
	schema, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s 必须是 schema 对象", at)
	}
	for key := range schema {
		switch key {
		case "type", "properties", "required", "items", "enum", "additionalProperties", "description":
		default:
			return fmt.Errorf("%s 使用了未支持的 JSON Schema 关键字 %q", at, key)
		}
	}
	typeName, ok := schema["type"].(string)
	if !ok {
		return fmt.Errorf("%s 必须指定 type", at)
	}
	switch typeName {
	case "object":
		if properties, exists := schema["properties"]; exists {
			values, ok := properties.(map[string]any)
			if !ok || len(values) > 128 {
				return fmt.Errorf("%s.properties 必须是最多 128 个字段的对象", at)
			}
			for name, child := range values {
				if err := validateOutputSchemaNode(child, at+".properties."+name); err != nil {
					return err
				}
			}
		}
		if required, exists := schema["required"]; exists {
			fields, ok := required.([]any)
			if !ok {
				return fmt.Errorf("%s.required 必须是字符串数组", at)
			}
			properties, _ := schema["properties"].(map[string]any)
			for _, field := range fields {
				name, ok := field.(string)
				if !ok || properties[name] == nil {
					return fmt.Errorf("%s.required 引用了未定义字段", at)
				}
			}
		}
		if additional, exists := schema["additionalProperties"]; exists {
			if _, ok := additional.(bool); !ok {
				return fmt.Errorf("%s.additionalProperties 只支持布尔值", at)
			}
		}
	case "array":
		if err := validateOutputSchemaNode(schema["items"], at+".items"); err != nil {
			return err
		}
	case "string", "number", "integer", "boolean":
	default:
		return fmt.Errorf("%s.type %q 不受支持", at, typeName)
	}
	if values, exists := schema["enum"]; exists {
		items, ok := values.([]any)
		if !ok || len(items) == 0 || len(items) > 128 {
			return fmt.Errorf("%s.enum 必须是 1–128 项数组", at)
		}
	}
	return nil
}

func validateStructuredOutput(rawSchema json.RawMessage, content string) error {
	schema, err := decodeStructuredJSON(string(rawSchema))
	if err != nil {
		return err
	}
	value, err := decodeStructuredJSON(content)
	if err != nil {
		return fmt.Errorf("最终回答不是单一 JSON 值：%w", err)
	}
	return validateOutputValue(schema, value, "$")
}

func equalStructuredJSON(left, right any) bool {
	if a, ok := left.(json.Number); ok {
		if b, ok := right.(json.Number); ok {
			x, xOK := new(big.Rat).SetString(a.String())
			y, yOK := new(big.Rat).SetString(b.String())
			return xOK && yOK && x.Cmp(y) == 0
		}
	}
	switch a := left.(type) {
	case []any:
		b, ok := right.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !equalStructuredJSON(a[i], b[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		b, ok := right.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for key, value := range a {
			other, exists := b[key]
			if !exists || !equalStructuredJSON(value, other) {
				return false
			}
		}
		return true
	default:
		return left == right
	}
}

func validateOutputValue(schemaValue, value any, at string) error {
	schema := schemaValue.(map[string]any)
	if enum, ok := schema["enum"].([]any); ok {
		matched := false
		for _, candidate := range enum {
			if equalStructuredJSON(candidate, value) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%s 不在 enum 允许值内", at)
		}
	}
	switch schema["type"] {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s 应为 object", at)
		}
		properties, _ := schema["properties"].(map[string]any)
		for _, required := range schemaRequired(schema) {
			if _, exists := object[required]; !exists {
				return fmt.Errorf("%s 缺少必需字段 %s", at, required)
			}
		}
		for name, field := range object {
			child, defined := properties[name]
			if !defined {
				if additional, exists := schema["additionalProperties"].(bool); exists && !additional {
					return fmt.Errorf("%s 包含未定义字段 %s", at, name)
				}
				continue
			}
			if err := validateOutputValue(child, field, at+"."+name); err != nil {
				return err
			}
		}
	case "array":
		array, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s 应为 array", at)
		}
		for i, item := range array {
			if err := validateOutputValue(schema["items"], item, fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("%s 应为 string", at)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s 应为 boolean", at)
		}
	case "number", "integer":
		number, ok := value.(json.Number)
		if !ok {
			return fmt.Errorf("%s 应为 number", at)
		}
		floating, err := number.Float64()
		if err != nil || schema["type"] == "integer" && math.Trunc(floating) != floating {
			return fmt.Errorf("%s 应为 %s", at, schema["type"])
		}
	}
	return nil
}

func schemaRequired(schema map[string]any) []string {
	values, _ := schema["required"].([]any)
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, value.(string))
	}
	return out
}
