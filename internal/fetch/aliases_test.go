package fetch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveAgent(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	got, err := ResolveAgent(missing, "example-agent-01")
	if err != nil || got != "example-agent-01" {
		t.Fatalf("missing file: got=%q err=%v", got, err)
	}

	aliasFile := filepath.Join(t.TempDir(), "agents.yaml")
	content := `default: 测试机1
agents:
  测试机1: example-agent-01
  TestBox: example-agent-02
`
	if err := os.WriteFile(aliasFile, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	if got, err := ResolveAgent(aliasFile, ""); err != nil || got != "example-agent-01" {
		t.Fatalf("default alias: got=%q err=%v", got, err)
	}
	if got, err := ResolveAgent(aliasFile, "测试机1"); err != nil || got != "example-agent-01" {
		t.Fatalf("chinese alias: got=%q err=%v", got, err)
	}
	if got, err := ResolveAgent(aliasFile, "testbox"); err != nil || got != "example-agent-02" {
		t.Fatalf("case-insensitive alias: got=%q err=%v", got, err)
	}
	if got, err := ResolveAgent(aliasFile, "raw-agent-id"); err != nil || got != "raw-agent-id" {
		t.Fatalf("passthrough: got=%q err=%v", got, err)
	}
}
