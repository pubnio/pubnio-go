package pubnio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// objectRule describes the JSON contract of a generated struct: a normal
// object's required and nullable fields, or the object variants of a union.
type objectRule struct {
	name     string
	required []string
	nullable []string
	variants []variantRule
}

type variantRule struct {
	fields   []string
	required []string
	nullable []string
}

var jsonFieldCache sync.Map // map[reflect.Type]map[string]struct{}

// knownJSONFields returns the JSON tags of a generated struct type.
func knownJSONFields(t reflect.Type) map[string]struct{} {
	if cached, ok := jsonFieldCache.Load(t); ok {
		return cached.(map[string]struct{})
	}
	fields := make(map[string]struct{})
	for index := 0; index < t.NumField(); index++ {
		field := t.Field(index)
		if field.PkgPath != "" {
			continue
		}
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name == "" {
			name = field.Name
		}
		fields[name] = struct{}{}
	}
	jsonFieldCache.Store(t, fields)
	return fields
}

func isJSONNull(data json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(data), []byte("null"))
}

func variantMatches(raw map[string]json.RawMessage, variant variantRule) bool {
	for key, value := range raw {
		if !slices.Contains(variant.fields, key) {
			return false
		}
		if isJSONNull(value) && !slices.Contains(variant.nullable, key) {
			return false
		}
	}
	for _, key := range variant.required {
		if _, ok := raw[key]; !ok {
			return false
		}
	}
	return true
}

// unmarshalObject decodes a generated struct strictly: unknown fields,
// missing required fields, and null values outside the contract are errors.
func unmarshalObject(data []byte, out any, rule *objectRule) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%s: expected a JSON object", rule.name)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return fmt.Errorf("%s: %w", rule.name, err)
	}
	allowed := knownJSONFields(reflect.TypeOf(out).Elem())
	for key := range raw {
		if _, ok := allowed[key]; !ok {
			return fmt.Errorf("%s: unknown field %q", rule.name, key)
		}
	}
	if len(rule.variants) > 0 {
		matched := false
		for _, variant := range rule.variants {
			if variantMatches(raw, variant) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%s: object does not match any contract variant", rule.name)
		}
	} else {
		for _, key := range rule.required {
			if _, ok := raw[key]; !ok {
				return fmt.Errorf("%s: missing required field %q", rule.name, key)
			}
		}
		for key, value := range raw {
			if isJSONNull(value) && !slices.Contains(rule.nullable, key) {
				return fmt.Errorf("%s: field %q must not be null", rule.name, key)
			}
		}
	}
	return json.Unmarshal(trimmed, out)
}
