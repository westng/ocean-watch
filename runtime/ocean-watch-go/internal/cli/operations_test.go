package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestOperationConfigReadsSelectedStateHome(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "ads-plan-monitor")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "config.json"), []byte(`{"fixture":"selected-home"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := operationConfig(root).Read(context.Background())
	if err != nil || config["fixture"] != "selected-home" {
		t.Fatalf("operation failed to read selected state home: %v %v", config, err)
	}
}
