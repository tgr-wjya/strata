package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPStdioLifecycleAndTools(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("EIPS/eip-1559.md", "---\neip: 1559\ntitle: Fee market change\nstatus: Final\nrequires: 2718\n---\n\n## Summary\nBase fee per gas is burned.\n")
	write("EIPS/eip-2718.md", "---\neip: 2718\ntitle: Typed Transaction Envelope\nstatus: Final\n---\n\n## Abstract\nEnvelope for typed transactions.\n")

	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"strata_pack","arguments":{"query":"base fee burned","budget_tokens":400}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"strata_affected","arguments":{"target":"eip-2718","depth":1}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	srv := NewServer(dir)
	if err := srv.Serve(strings.NewReader(reqs), &out); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSON-RPC responses (notification has no response), got %d:\n%s", len(lines), out.String())
	}

	// Verify tools/list
	var listResp map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	resObj := listResp["result"].(map[string]any)
	tools := resObj["tools"].([]any)
	if len(tools) != 5 {
		t.Fatalf("expected 5 MCP tools, got %d", len(tools))
	}

	// Verify strata_pack response includes eip-1559 and eip-2718
	if !strings.Contains(lines[2], "eip-1559") || !strings.Contains(lines[2], "eip-2718") {
		t.Fatalf("strata_pack response missing expected docs: %s", lines[2])
	}

	// Verify strata_affected response includes eip-1559
	if !strings.Contains(lines[3], "eip-1559") {
		t.Fatalf("strata_affected response missing eip-1559: %s", lines[3])
	}
}
