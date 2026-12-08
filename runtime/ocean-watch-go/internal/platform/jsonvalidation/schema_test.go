package jsonvalidation

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
)

func TestExactNumbersValidateWithoutChangingWireValue(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer","maximum":9007199254740993},"amount":{"type":"number","multipleOf":0.1}},"required":["id","amount"],"additionalProperties":false}`)
	value := map[string]any{"id": json.Number("9007199254740993"), "amount": json.Number("0.3")}
	if err := Validate(schema, value); err != nil {
		t.Fatal("valid exact decimal or long integer was rejected", err)
	}
	if value["id"].(json.Number).String() != "9007199254740993" || value["amount"].(json.Number).String() != "0.3" {
		t.Fatal("wire numbers were mutated")
	}
	value["id"] = json.Number("9007199254740994")
	if Validate(schema, value) == nil {
		t.Fatal("rounded integer exceeded exact maximum")
	}
	value["id"] = json.Number("1")
	value["amount"] = json.Number("0.31")
	if Validate(schema, value) == nil {
		t.Fatal("invalid exact decimal multiple accepted")
	}
}

func TestValidationRejectsRemoteReferencesAndUnexpectedFields(t *testing.T) {
	for _, schema := range []json.RawMessage{json.RawMessage(`{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema"}}}`), json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)} {
		if Validate(schema, map[string]any{"x": "value"}) == nil {
			t.Fatal("remote or unknown field was accepted")
		}
	}
}

func TestCompiledSchemaCachePreservesExactNumericScopes(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"x":{"type":"integer","maximum":1},"y":{"type":"integer","maximum":2}}}`)
	for _, value := range []map[string]any{
		{"x": json.Number("1")},
		{"y": json.Number("2")},
		{"x": json.Number("1"), "y": json.Number("2")},
	} {
		if err := Validate(schema, value); err != nil {
			t.Fatalf("valid numeric scope was rejected: %#v: %v", value, err)
		}
	}
	for _, value := range []map[string]any{
		{"x": json.Number("2")},
		{"y": json.Number("3")},
		{"x": json.Number("1"), "y": json.Number("3")},
	} {
		if Validate(schema, value) == nil {
			t.Fatalf("out-of-range number was accepted: %#v", value)
		}
	}
}

func TestValidateRejectsTrailingSchemaJSON(t *testing.T) {
	if Validate(json.RawMessage(`{"type":"object"} {}`), map[string]any{}) == nil {
		t.Fatal("trailing schema JSON was accepted")
	}
	if Validate(json.RawMessage(`{"type":"object","properties":{"x":{"type":"number","minimum":"0"}}}`), map[string]any{"x": json.Number("1")}) == nil {
		t.Fatal("malformed numeric schema was accepted")
	}
}

func TestCompiledSchemaCanValidateConcurrently(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"count":{"type":"integer","minimum":1,"maximum":100}}}`)
	const callers = 16
	var wait sync.WaitGroup
	errors := make(chan error, callers)
	for range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for range 20 {
				if err := Validate(schema, map[string]any{"count": json.Number("100")}); err != nil {
					errors <- err
					return
				}
			}
		}()
	}
	wait.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
}

func TestCompiledSchemaCacheEvictsOldestEntryAtCapacity(t *testing.T) {
	var firstKey, lastKey [sha256.Size]byte
	for index := range maxSchemaCacheEntries + 1 {
		raw := []byte(fmt.Sprintf(`{"type":"object","$comment":"schema-%d"}`, index))
		resolved, err := resolveSchema(raw)
		if err != nil || resolved == nil {
			t.Fatalf("resolve schema %d: %v", index, err)
		}
		key := sha256.Sum256(raw)
		if index == 0 {
			firstKey = key
		}
		if index == maxSchemaCacheEntries {
			lastKey = key
		}
	}
	if _, exists := resolvedSchemas.entries[firstKey]; exists {
		t.Fatal("oldest compiled schema remained after the cache reached capacity")
	}
	if _, exists := resolvedSchemas.entries[lastKey]; !exists {
		t.Fatal("recent compiled schema was evicted with the oldest entry")
	}
	if len(resolvedSchemas.entries) != maxSchemaCacheEntries || resolvedSchemas.bytes > maxSchemaCacheBytes {
		t.Fatalf("compiled schema cache exceeded its bounds: entries=%d bytes=%d", len(resolvedSchemas.entries), resolvedSchemas.bytes)
	}
}

func BenchmarkValidate(b *testing.B) {
	schema := json.RawMessage(`{
		"type":"object",
		"required":["advertiser_id","start_date","end_date","page_size"],
		"additionalProperties":false,
		"properties":{
			"advertiser_id":{"type":"string","pattern":"^[1-9][0-9]{0,63}$"},
			"start_date":{"type":"string","format":"date"},
			"end_date":{"type":"string","format":"date"},
			"page_size":{"type":"integer","minimum":1,"maximum":100},
			"dimensions":{"type":"array","maxItems":20,"items":{"type":"string","minLength":1}},
			"filters":{"type":"array","maxItems":20,"items":{
				"type":"object","additionalProperties":false,
				"required":["field","operator","values"],
				"properties":{
					"field":{"type":"string","minLength":1,"maxLength":128},
					"operator":{"type":"integer","minimum":1,"maximum":5},
					"values":{"type":"array","maxItems":100,"items":{"type":"string","maxLength":256}}
				}
			}}
		}
	}`)
	value := map[string]any{
		"advertiser_id": "1000000000000001",
		"start_date":    "2026-12-01",
		"end_date":      "2026-12-07",
		"page_size":     json.Number("100"),
		"dimensions":    []any{"advertiser_id", "stat_cost", "date"},
		"filters": []any{map[string]any{
			"field": "stat_cost", "operator": json.Number("2"), "values": []any{"100.25"},
		}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := Validate(schema, value); err != nil {
			b.Fatal(err)
		}
	}
}
