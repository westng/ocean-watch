package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/policy"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/domain/configuration"
	dt "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/domain/templates"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/resources"
)

func executeFixturePolicy(t *testing.T) *policy.Instance {
	t.Helper()
	instance, err := policy.New(policy.Config{Mode: "execute", Toolsets: []string{"core", "marketing", "qianchuan", "reports"}})
	if err != nil {
		t.Fatal(err)
	}
	return &instance
}

func TestTemplateCommandsEnforcePersistedSubjectPolicy(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "ads-plan-monitor")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	config, err := resources.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	_, sources, err := dt.QianchuanProductCreateSources(config)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1001", "2002"} {
		candidate, err := dt.BuildQianchuanProductTemplate(sources[0].Template, dt.QianchuanProductCreateInput{TemplateID: "qcpt_" + id, TemplateName: "fixture" + id, AdvertiserID: id, ProductName: "fixture", ProductIDs: []any{"3001"}})
		if err != nil {
			t.Fatal(err)
		}
		config, err = dt.ApplyQianchuanProductTemplate(config, candidate)
		if err != nil {
			t.Fatal(err)
		}
	}
	config["business_policy"] = map[string]any{"mode": "plan", "toolsets": []string{"core", "qianchuan"}, "allowed_subjects": map[string]any{"qianchuan": map[string]any{"advertiser": []string{"1001"}}}}
	payload, _ := json.Marshal(config)
	path := filepath.Join(directory, "config.json")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	stdout := new(bytes.Buffer)
	runner := Runner{Routes: application.DefaultRouteManifest(), Stdout: stdout, Cwd: root, UserHome: root, Getenv: func(key string) string {
		switch key {
		case "OCEAN_WATCH_HOME":
			return root
		case "OCEAN_WATCH_MANAGED_RUNTIME":
			return "1"
		}
		return ""
	}}
	for _, args := range [][]string{{"templates", "delete", "--channel", "qianchuan", "--template", "qcpt_2002", "--submit"}, {"qc-templates", "update", "--selector", "qcpt_2002", "--budget", "100", "--submit"}} {
		stdout.Reset()
		if runner.Execute(context.Background(), args) == 0 {
			t.Fatalf("foreign command accepted: %v %s", args, stdout)
		}
		actual, _ := os.ReadFile(path)
		if !bytes.Equal(payload, actual) {
			t.Fatal("rejected command changed config")
		}
	}
	stdout.Reset()
	if code := runner.Execute(context.Background(), []string{"templates", "delete", "--channel", "qianchuan", "--template", "qcpt_1001", "--submit"}); code != 0 {
		t.Fatalf("allowed delete: %s", stdout)
	}
	actual, _ := os.ReadFile(path)
	var updated map[string]any
	if err := json.Unmarshal(actual, &updated); err != nil {
		t.Fatal(err)
	}
	rows := configuration.Object(updated["qianchuan_product_templates"])
	if len(rows) != 1 || rows["qcpt_2002"] == nil {
		t.Fatal("allowed delete removed foreign template")
	}
}

func TestPreviewBlocksLegacyBusinessWritesBeforeRuntimePreparation(t *testing.T) {
	stdout := new(bytes.Buffer)
	runner := Runner{Policy: executeFixturePolicy(t), RuntimeVersion: "1.1.0-alpha.1", Routes: application.DefaultRouteManifest(), Stdout: stdout, Cwd: t.TempDir(), UserHome: t.TempDir(), Getenv: func(string) string { return "" }}
	for _, args := range [][]string{{"plans", "batch-qianchuan-works", "--submit", "--preflight-id", "fixture"}, {"plans", "update-budget", "--submit"}, {"qc-plans", "update-status", "--submit"}, {"plans", "update-budget", "-submit"}, {"qc-plans", "update-status", "-submit=true"}} {
		stdout.Reset()
		if runner.Execute(context.Background(), args) != 2 || !strings.Contains(stdout.String(), "preview_write_unavailable") {
			t.Fatalf("legacy write escaped preview: %s", stdout)
		}
	}
}

func TestCLIPlanModeAllowsPreviewButDeniesSubmissionAndForeignAccounts(t *testing.T) {
	instance, _ := policy.New(policy.Config{Mode: "plan", Toolsets: []string{"core", "marketing", "qianchuan", "reports"}, AllowedSubjects: map[string]map[string][]string{"marketing": {"advertiser": {"1001"}}}})
	stdout := new(bytes.Buffer)
	runner := Runner{Policy: &instance, Routes: application.DefaultRouteManifest(), Stdout: stdout, Cwd: t.TempDir(), UserHome: t.TempDir(), Getenv: func(string) string { return "" }}
	for _, args := range [][]string{{"plans", "update-budget", "--advertiser-id", "1001", "--promotion-id", "2001", "--value", "30", "--submit"}, {"plans", "update-budget", "--advertiser-id", "999", "--promotion-id", "2001", "--value", "30"}} {
		stdout.Reset()
		if runner.Execute(context.Background(), args) != 2 || !strings.Contains(stdout.String(), "policy_denied") {
			t.Fatal("CLI execution or local scope escaped startup policy")
		}
	}
}
