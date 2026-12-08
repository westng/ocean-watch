// Package jsonvalidation validates exact JSON numbers without changing wire
// arguments. json.Number is a string type to reflection-based validators.
package jsonvalidation

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
)

var ErrSchema = errors.New("JSON schema validation failed")

const (
	maxCacheableSchemaBytes = 256 << 10
	maxSchemaCacheBytes     = 4 << 20
	maxSchemaCacheEntries   = 128
)

type compiledSchema struct {
	bytes    []byte
	resolved *jsonschema.Resolved
}

var resolvedSchemas = struct {
	sync.RWMutex
	entries map[[sha256.Size]byte]compiledSchema
	order   [maxSchemaCacheEntries][sha256.Size]byte
	start   int
	count   int
	bytes   int
}{entries: make(map[[sha256.Size]byte]compiledSchema)}

func Validate(raw json.RawMessage, value any) error {
	var schema jsonschema.Schema
	if json.Unmarshal(raw, &schema) != nil || schema.Type != "object" {
		return ErrSchema
	}
	var exact map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&exact) != nil {
		return ErrSchema
	}
	if err := validateExactNumbers(exact, value); err != nil {
		return err
	}
	// The library applies numeric constraints using float64. Those constraints
	// were already checked with rational arithmetic; avoid re-rounding decimals.
	removeCheckedNumericConstraints(exact, value)
	validationSchema, err := json.Marshal(exact)
	if err != nil {
		return ErrSchema
	}
	validation, err := validationValue(value)
	if err != nil {
		return err
	}
	resolved, err := resolveSchema(validationSchema)
	if err != nil || resolved.Validate(validation) != nil {
		return ErrSchema
	}
	return nil
}

func resolveSchema(raw []byte) (*jsonschema.Resolved, error) {
	var key [sha256.Size]byte
	cacheable := len(raw) <= maxCacheableSchemaBytes
	if cacheable {
		key = sha256.Sum256(raw)
		if resolved, ok := cachedSchema(key, raw); ok {
			return resolved, nil
		}
	}

	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, ErrSchema
	}
	resolved, err := schema.Resolve(&jsonschema.ResolveOptions{
		Loader: func(*url.URL) (*jsonschema.Schema, error) { return nil, ErrSchema },
	})
	if err != nil {
		return nil, err
	}
	if cacheable {
		resolved = cacheSchema(key, raw, resolved)
	}
	return resolved, nil
}

func cachedSchema(key [sha256.Size]byte, raw []byte) (*jsonschema.Resolved, bool) {
	resolvedSchemas.RLock()
	entry, exists := resolvedSchemas.entries[key]
	resolvedSchemas.RUnlock()
	if !exists || !bytes.Equal(entry.bytes, raw) {
		return nil, false
	}
	return entry.resolved, true
}

func cacheSchema(key [sha256.Size]byte, raw []byte, resolved *jsonschema.Resolved) *jsonschema.Resolved {
	resolvedSchemas.Lock()
	defer resolvedSchemas.Unlock()
	if entry, exists := resolvedSchemas.entries[key]; exists {
		if bytes.Equal(entry.bytes, raw) {
			return entry.resolved
		}
		// A digest collision must never select or replace another compiled schema.
		return resolved
	}
	for len(resolvedSchemas.entries) >= maxSchemaCacheEntries || resolvedSchemas.bytes+len(raw) > maxSchemaCacheBytes {
		oldest := resolvedSchemas.order[resolvedSchemas.start]
		entry := resolvedSchemas.entries[oldest]
		delete(resolvedSchemas.entries, oldest)
		resolvedSchemas.bytes -= len(entry.bytes)
		resolvedSchemas.order[resolvedSchemas.start] = [sha256.Size]byte{}
		resolvedSchemas.start = (resolvedSchemas.start + 1) % maxSchemaCacheEntries
		resolvedSchemas.count--
	}
	resolvedSchemas.entries[key] = compiledSchema{bytes: append([]byte(nil), raw...), resolved: resolved}
	resolvedSchemas.bytes += len(raw)
	insertAt := (resolvedSchemas.start + resolvedSchemas.count) % maxSchemaCacheEntries
	resolvedSchemas.order[insertAt] = key
	resolvedSchemas.count++
	return resolved
}

func validationValue(value any) (any, error) {
	switch typed := value.(type) {
	case json.Number:
		if !strings.ContainsAny(typed.String(), ".eE") {
			if integer, err := strconv.ParseInt(typed.String(), 10, 64); err == nil {
				return integer, nil
			}
		}
		number, err := strconv.ParseFloat(typed.String(), 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, ErrSchema
		}
		return number, nil
	case map[string]any:
		copy := map[string]any{}
		for name, value := range typed {
			item, err := validationValue(value)
			if err != nil {
				return nil, err
			}
			copy[name] = item
		}
		return copy, nil
	case []any:
		copy := []any{}
		for _, value := range typed {
			item, err := validationValue(value)
			if err != nil {
				return nil, err
			}
			copy = append(copy, item)
		}
		return copy, nil
	default:
		return value, nil
	}
}

func validateExactNumbers(schema map[string]any, value any) error {
	if number, ok := value.(json.Number); ok {
		numeric, valid := new(big.Rat).SetString(number.String())
		if !valid {
			return ErrSchema
		}
		if schema["type"] == "integer" && !numeric.IsInt() {
			return ErrSchema
		}
		if choices, ok := schema["enum"].([]any); ok {
			matched := false
			for _, choice := range choices {
				if raw, ok := choice.(json.Number); ok {
					candidate, valid := new(big.Rat).SetString(raw.String())
					if valid && numeric.Cmp(candidate) == 0 {
						matched = true
						break
					}
				}
			}
			if !matched {
				return ErrSchema
			}
		}
		for _, constraint := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf"} {
			raw, present := schema[constraint].(json.Number)
			if !present {
				continue
			}
			bound, valid := new(big.Rat).SetString(raw.String())
			if !valid {
				return ErrSchema
			}
			comparison := numeric.Cmp(bound)
			switch constraint {
			case "minimum":
				if comparison < 0 {
					return ErrSchema
				}
			case "maximum":
				if comparison > 0 {
					return ErrSchema
				}
			case "exclusiveMinimum":
				if comparison <= 0 {
					return ErrSchema
				}
			case "exclusiveMaximum":
				if comparison >= 0 {
					return ErrSchema
				}
			case "multipleOf":
				if bound.Sign() <= 0 || !new(big.Rat).Quo(numeric, bound).IsInt() {
					return ErrSchema
				}
			}
		}
	}
	if object, ok := value.(map[string]any); ok {
		properties, _ := schema["properties"].(map[string]any)
		for name, value := range object {
			child, _ := properties[name].(map[string]any)
			if err := validateExactNumbers(child, value); err != nil {
				return err
			}
		}
	}
	if array, ok := value.([]any); ok {
		child, _ := schema["items"].(map[string]any)
		for _, value := range array {
			if err := validateExactNumbers(child, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func removeCheckedNumericConstraints(schema map[string]any, value any) {
	if _, ok := value.(json.Number); ok {
		for _, name := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf"} {
			delete(schema, name)
		}
	}
	if object, ok := value.(map[string]any); ok {
		properties, _ := schema["properties"].(map[string]any)
		for name, childValue := range object {
			child, _ := properties[name].(map[string]any)
			removeCheckedNumericConstraints(child, childValue)
		}
	}
	if array, ok := value.([]any); ok {
		child, _ := schema["items"].(map[string]any)
		for _, childValue := range array {
			removeCheckedNumericConstraints(child, childValue)
		}
	}
}
