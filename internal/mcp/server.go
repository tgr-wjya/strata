package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/tgr-wjya/strata/internal/engine"
	"github.com/tgr-wjya/strata/internal/store"
)

const (
	ProtocolVersion = "2024-11-05"
	ServerName      = "strata"
	ServerVersion   = "0.1.0"
)

type Server struct {
	Root string
}

func NewServer(root string) *Server {
	return &Server{Root: root}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) Serve(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}

		// Notifications have no ID and receive no response
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		resp := s.handle(req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handle(req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    ServerName,
					"version": ServerVersion,
				},
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": toolDefinitions()}}
	case "tools/call":
		return s.handleToolCall(req)
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}
	}
}

func (s *Server) handleToolCall(req rpcRequest) rpcResponse {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "invalid tool call params"},
		}
	}

	st, _, err := store.OpenOrBuild(s.Root)
	if err != nil {
		return toolErr(req.ID, fmt.Sprintf("index open failed: %v", err))
	}
	defer st.Close()

	switch params.Name {
	case "strata_atlas":
		maxPer := argInt(params.Arguments, "max_per_domain", 15)
		res, err := engine.Atlas(st, maxPer)
		if err != nil {
			return toolErr(req.ID, err.Error())
		}
		return toolOK(req.ID, res)

	case "strata_pack":
		q := argStr(params.Arguments, "query")
		budget := argInt(params.Arguments, "budget_tokens", 4000)
		incDep := argBool(params.Arguments, "include_deprecated", false)
		res, err := engine.Pack(st, engine.PackOptions{
			Query:             q,
			BudgetTokens:      budget,
			IncludeDeprecated: incDep,
		})
		if err != nil {
			return toolErr(req.ID, err.Error())
		}
		return toolOK(req.ID, res)

	case "strata_affected":
		target := argStr(params.Arguments, "target")
		depth := argInt(params.Arguments, "depth", 2)
		res, err := engine.Affected(st, target, depth)
		if err != nil {
			return toolErr(req.ID, err.Error())
		}
		return toolOK(req.ID, res)

	case "strata_search":
		q := argStr(params.Arguments, "query")
		limit := argInt(params.Arguments, "limit", 10)
		hits, err := st.SearchSections(q, limit)
		if err != nil {
			return toolErr(req.ID, err.Error())
		}
		return toolOK(req.ID, map[string]any{"query": q, "count": len(hits), "results": hits})

	case "strata_diff_check":
		baseRef := argStr(params.Arguments, "base_ref")
		res, err := engine.DiffCheck(st, baseRef)
		if err != nil {
			return toolErr(req.ID, err.Error())
		}
		return toolOK(req.ID, res)

	default:
		return toolErr(req.ID, fmt.Sprintf("unknown tool: %s", params.Name))
	}
}

func toolOK(id json.RawMessage, payload any) rpcResponse {
	b, _ := json.MarshalIndent(payload, "", "  ")
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": string(b)},
			},
		},
	}
}

func toolErr(id json.RawMessage, msg string) rpcResponse {
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"isError": true,
			"content": []map[string]any{
				{"type": "text", "text": msg},
			},
		},
	}
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "strata_atlas",
			"description": "Return a compact domain-grouped atlas of the Markdown corpus (authority-sorted, minimal tokens).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"max_per_domain": map[string]any{"type": "integer", "description": "Max documents shown per domain (default 15)"},
				},
			},
		},
		{
			"name":        "strata_pack",
			"description": "Pack an authority-aware, token-budgeted context slice for a query or doc ID, excluding withdrawn/superseded docs by default and pulling 1-hop required dependencies.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":              map[string]any{"type": "string", "description": "Search query or document ID"},
					"budget_tokens":      map[string]any{"type": "integer", "description": "Strict token budget (default 4000)"},
					"include_deprecated": map[string]any{"type": "boolean", "description": "Include withdrawn/deprecated/superseded docs (default false)"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "strata_affected",
			"description": "Traverse bidirectional graph links (requires, related, mdlinks, wikilinks, citations) up to depth hops.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target": map[string]any{"type": "string", "description": "Document ID, title, path, or alias"},
					"depth":  map[string]any{"type": "integer", "description": "Max hop depth (default 2)"},
				},
				"required": []string{"target"},
			},
		},
		{
			"name":        "strata_search",
			"description": "BM25 section-level full-text search returning exact file paths and line ranges.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Keywords or phrase"},
					"limit": map[string]any{"type": "integer", "description": "Max sections to return (default 10)"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "strata_diff_check",
			"description": "Compute downstream blast radius for Markdown files modified in git working tree or relative to base_ref.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"base_ref": map[string]any{"type": "string", "description": "Optional git base ref (e.g. main..HEAD); empty checks working tree"},
				},
			},
		},
	}
}

func argStr(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func argInt(m map[string]any, key string, def int) int {
	if v, ok := m[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		}
	}
	return def
}

func argBool(m map[string]any, key string, def bool) bool {
	if v, ok := m[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return def
}
