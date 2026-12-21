package server

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
)

// Validate the structural subset of JSON Schema used by plugin tools. Doing
// this before starting a handler makes a malformed call safe to correct.
type pluginArgumentSchema struct {
	Type                 any                              `json:"type"`
	Required             []string                         `json:"required"`
	DependentRequired    map[string][]string              `json:"dependentRequired"`
	Properties           map[string]*pluginArgumentSchema `json:"properties"`
	Items                *pluginArgumentSchema            `json:"items"`
	Enum                 []any                            `json:"enum"`
	AdditionalProperties json.RawMessage                  `json:"additionalProperties"`
}

func pluginArgumentTypeMatches(kind string, value any) bool {
	switch kind {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "number":
		_, ok := value.(float64)
		return ok
	case "integer":
		n, ok := value.(float64)
		return ok && math.Trunc(n) == n
	case "null":
		return value == nil
	default:
		return true // Ignore schema types this validator does not recognize.
	}
}

func (s *pluginArgumentSchema) check(value any, path string, depth int) error {
	if s == nil || depth > 32 {
		return nil
	}
	switch kind := s.Type.(type) {
	case string:
		if !pluginArgumentTypeMatches(kind, value) {
			return fmt.Errorf("%s 应为 %s", path, kind)
		}
	case []any:
		match := false
		for _, k := range kind {
			if name, ok := k.(string); ok && pluginArgumentTypeMatches(name, value) {
				match = true
			}
		}
		if !match {
			return fmt.Errorf("%s 类型不匹配", path)
		}
	}
	if len(s.Enum) != 0 {
		match := false
		for _, option := range s.Enum {
			match = match || reflect.DeepEqual(value, option)
		}
		if !match {
			return fmt.Errorf("%s 不在允许值 %v 中", path, s.Enum)
		}
	}
	if object, ok := value.(map[string]any); ok {
		required := append([]string(nil), s.Required...)
		for key, dependencies := range s.DependentRequired {
			if _, present := object[key]; present {
				required = append(required, dependencies...)
			}
		}
		sort.Strings(required)
		for _, key := range required {
			if v, present := object[key]; !present || v == nil {
				return fmt.Errorf("%s 缺少必填参数 %s", path, key)
			}
		}
		var additional bool
		closed := len(s.AdditionalProperties) > 0 && json.Unmarshal(s.AdditionalProperties, &additional) == nil && !additional
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			child, declared := s.Properties[key]
			if !declared && closed {
				return fmt.Errorf("%s 包含未声明的参数 %s", path, key)
			}
			if err := child.check(object[key], path+"."+key, depth+1); err != nil {
				return err
			}
		}
	}
	if items, ok := value.([]any); ok && s.Items != nil {
		for i, item := range items {
			if err := s.Items.check(item, fmt.Sprintf("%s[%d]", path, i), depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// Caller holds a.mu. Plugins without a usable schema retain their existing
// execution path. A rejected request has not entered the plugin.
func (a *App) pluginInputErrorLocked(pluginID, tool string, args map[string]any) error {
	var surface struct {
		Plugins []struct {
			ID    string `json:"id"`
			Tools []struct {
				Name       string          `json:"name"`
				Parameters json.RawMessage `json:"parameters"`
			} `json:"tools"`
		} `json:"plugins"`
	}
	if json.Unmarshal(a.pluginSurface, &surface) != nil {
		return nil
	}
	for _, p := range surface.Plugins {
		if p.ID != pluginID {
			continue
		}
		for _, definition := range p.Tools {
			if definition.Name != tool {
				continue
			}
			var schema pluginArgumentSchema
			if json.Unmarshal(definition.Parameters, &schema) != nil {
				return nil
			}
			encoded, err := json.Marshal(args)
			var normalized any
			if err != nil || json.Unmarshal(encoded, &normalized) != nil {
				return nil
			}
			if err := schema.check(normalized, "arguments", 0); err != nil {
				return fmt.Errorf("插件工具 %s 的 %w；调用尚未执行，请修正参数", tool, err)
			}
			return nil
		}
	}
	return nil
}
