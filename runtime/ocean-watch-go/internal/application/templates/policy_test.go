package templates

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/policy"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/domain/configuration"
)

func templatePolicyFixture(t *testing.T) (*lifecycleStoreSpy, *policy.Instance) {
	t.Helper()
	config := applicationTemplateFixture()
	rows := config["plan_templates"].(map[string]any)
	foreign := configuration.CloneMap(rows[applicationMarketingTemplateName].(map[string]any))
	foreign["display_name"] = "foreign"
	foreign["bindings"].(map[string]any)["advertiser_id"] = "2"
	rows["foreign"] = foreign
	instance, err := policy.New(policy.Config{Mode: "plan", Toolsets: []string{"core", "marketing"}, AllowedSubjects: map[string]map[string][]string{"marketing": {"advertiser": {"1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return &lifecycleStoreSpy{config: config, revision: "r1"}, &instance
}

func TestTemplatePolicyHidesForeignTemplatesAndPreservesThemOnWrite(t *testing.T) {
	store, instance := templatePolicyFixture(t)
	query := Query{Store: store, VersionedStore: store, Policy: instance}
	listed, err := query.ListVersioned(context.Background(), "marketing", true)
	if err != nil {
		t.Fatal(err)
	}
	if listed.Value["summary"].(map[string]any)["business_template_count"] != 1 {
		t.Fatal("foreign template listed")
	}
	if _, err := query.ShowExactVersioned(context.Background(), "marketing", "foreign"); err == nil {
		t.Fatal("foreign detail exposed")
	}
	lifecycle := Lifecycle{Store: WithPolicy(store, instance)}
	if _, err := lifecycle.Delete(context.Background(), "marketing", "foreign", true, true); err == nil || store.casCalls != 0 {
		t.Fatal("foreign template deleted")
	}
	if _, err := lifecycle.SetCopy(context.Background(), applicationMarketingTemplateName, nil, "foreign"); err == nil || store.casCalls != 0 {
		t.Fatal("foreign copy source exposed")
	}
	if _, err := lifecycle.Delete(context.Background(), "marketing", applicationMarketingTemplateName, false, true); err != nil {
		t.Fatal(err)
	}
	written := store.written["plan_templates"].(map[string]any)
	if len(written) != 1 || !reflect.DeepEqual(written["foreign"], store.config["plan_templates"].(map[string]any)["foreign"]) {
		t.Fatal("allowed write damaged hidden template")
	}
}

func TestTemplatePolicyRejectsRebindingAndHiddenIDReplacement(t *testing.T) {
	for _, replace := range []bool{false, true} {
		store, instance := templatePolicyFixture(t)
		scoped := WithPolicy(store, instance)
		visible, revision, err := scoped.ReadWithRevision(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		rows := visible["plan_templates"].(map[string]any)
		row := rows[applicationMarketingTemplateName].(map[string]any)
		if replace {
			rows["foreign"] = row
		} else {
			row["bindings"].(map[string]any)["advertiser_id"] = "2"
		}
		if err := scoped.CompareAndSwap(context.Background(), revision, visible); !errors.Is(err, policy.ErrDenied) || store.casCalls != 0 {
			t.Fatalf("foreign mutation accepted: %v", err)
		}
	}
}

func TestTemplatePolicyPreservesCASConflict(t *testing.T) {
	store, instance := templatePolicyFixture(t)
	scoped := WithPolicy(store, instance)
	config, revision, err := scoped.ReadWithRevision(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	store.revision = "r2"
	if err := scoped.CompareAndSwap(context.Background(), revision, config); err == nil || store.casCalls != 0 {
		t.Fatal("stale scoped write accepted")
	}
}

func TestTemplatePolicyCreationPreservesHiddenTemplates(t *testing.T) {
	store, instance := templatePolicyFixture(t)
	scoped := WithPolicy(store, instance)
	visible, revision, err := scoped.ReadWithRevision(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rows := visible["plan_templates"].(map[string]any)
	row := configuration.CloneMap(rows[applicationMarketingTemplateName].(map[string]any))
	row["display_name"] = "new"
	rows["new"] = row
	if err := scoped.CompareAndSwap(context.Background(), revision, visible); err != nil {
		t.Fatal(err)
	}
	written := store.written["plan_templates"].(map[string]any)
	if len(written) != 3 || written["foreign"] == nil || written["new"] == nil {
		t.Fatal("creation dropped hidden or existing templates")
	}
}
