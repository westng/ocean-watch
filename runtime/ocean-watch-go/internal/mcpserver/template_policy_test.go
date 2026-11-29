package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/policy"
)

func TestTemplateMCPFiltersSubjectsAndReturnsSchemaValidEmptyLists(t *testing.T) {
	for _, empty := range []bool{false, true} {
		config := mcpTemplateConfig()
		if empty {
			config["plan_templates"] = map[string]any{}
			config["qianchuan_product_templates"] = map[string]any{}
		}
		instance, err := policy.New(policy.Config{Mode: "read", Toolsets: []string{"core", "marketing", "qianchuan"}, AllowedSubjects: map[string]map[string][]string{"qianchuan": {"advertiser": {"9999"}}}})
		if err != nil {
			t.Fatal(err)
		}
		store := &versionedStore{config: config, revision: "r1"}
		runtime := Runtime{Query: applicationQuery(store), Policy: &instance}
		ct, st := mcp.NewInMemoryTransports()
		server, err := runtime.NewServer("test").Connect(context.Background(), st, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil)
		session, err := client.Connect(context.Background(), ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		for _, channel := range []string{"qianchuan", "all"} {
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_templates", Arguments: map[string]any{"channel": channel, "limit": 1}})
			if err != nil || result.IsError {
				t.Fatalf("list: %+v %v", result, err)
			}
			var schema jsonschema.Schema
			if err := json.Unmarshal([]byte(listOutputSchema), &schema); err != nil {
				t.Fatal(err)
			}
			resolved, err := schema.Resolve(nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := resolved.Validate(decodeStructured[map[string]any](t, result)); err != nil {
				t.Fatal(err)
			}
			out := decodeStructured[listOutput](t, result)
			want := 0
			if !empty && channel == "all" {
				want = 1
			}
			if out.TotalCount != want || len(out.Items) != want || out.NextCursor != nil {
				t.Fatalf("filtered pagination exposed rows: %+v", out)
			}
		}
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_template", Arguments: map[string]any{"channel": "qianchuan", "template_id": "qcpt_test"}})
		if err != nil || !result.IsError {
			t.Fatalf("foreign detail allowed: %+v %v", result, err)
		}
	}
}
