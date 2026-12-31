package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const mcpClientProtocol = "2026-07-28"

func callMCPMethod(ctx context.Context, cmd *cobra.Command, method string, params map[string]any) (json.RawMessage, error) {
	serverURL := resolveMCPServerURL(cmd)
	if serverURL == "" {
		return nil, errors.New("no DeepORG server configured — run `deeporg cli setup <server-url>` first")
	}

	endpoint, err := url.Parse(serverURL)
	if err != nil {
		return nil, err
	}
	stateless := deepORGMCPPath(strings.TrimRight(endpoint.Path, "/"))
	if stateless {
		clientParams := make(map[string]any, len(params)+1)
		maps.Copy(clientParams, params)
		clientParams["_meta"] = map[string]any{
			"io.modelcontextprotocol/protocolVersion":    mcpClientProtocol,
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "deeporg-cli", "version": version},
		}
		params = clientParams
	}
	reqID := mcpClientReqID.Add(1)
	rpc := jsonRPCRequest{JSONRPC: "2.0", ID: reqID, Method: method, Params: params}
	body, err := json.Marshal(rpc)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	respBody, err := postClientJSON(ctx, serverURL, body, method, params, stateless)
	if err != nil {
		return nil, err
	}
	var envelope jsonRPCResponse
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return nil, fmt.Errorf("decode JSON-RPC response: %w (body: %s)", err, string(respBody))
	}
	if envelope.Error != nil {
		return nil, fmt.Errorf("MCP error %d: %s", envelope.Error.Code, envelope.Error.Message)
	}
	return envelope.Result, nil
}

func readMCPResource(ctx context.Context, cmd *cobra.Command, uri string) (json.RawMessage, error) {
	return callMCPMethod(ctx, cmd, "resources/read", map[string]any{"uri": uri})
}

// Data commands use the normal account API. Preserve any account prefix
// selected at sign-in. Never retry a failed write on a different transport.
func callCLIData(ctx context.Context, cmd *cobra.Command, name string, args map[string]any) (json.RawMessage, error) {
	address := resolveMCPServerURL(cmd)
	if address == "" {
		return nil, errors.New("no DeepORG server configured — run `deeporg cli setup <server-url>` first")
	}
	endpoint, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	path := strings.TrimRight(endpoint.Path, "/")
	if !strings.HasSuffix(path, "/mcp") {
		return nil, errors.New("expected a DeepORG MCP URL from cli setup")
	}
	endpoint.Path = strings.TrimSuffix(path, "/mcp") + "/cli"
	endpoint.RawPath = ""
	body, err := json.Marshal(map[string]any{"name": name, "arguments": args})
	if err != nil {
		return nil, err
	}
	return postClientJSON(ctx, endpoint.String(), body, "", nil, false)
}

func postClientJSON(ctx context.Context, serverURL string, body []byte, method string, params map[string]any, stateless bool) (json.RawMessage, error) {
	timeout := mcpClientTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	httpClient := &http.Client{Timeout: timeout}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if method != "" {
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	if stateless {
		req.Header.Set("Mcp-Protocol-Version", mcpClientProtocol)
		req.Header.Set("Mcp-Method", method)
		nameKey := "name"
		if method == "resources/read" {
			nameKey = "uri"
		}
		if name, ok := params[nameKey].(string); ok {
			req.Header.Set("Mcp-Name", name)
		}
	}
	if auth := resolveMCPAuth(); auth != "" {
		req.Header.Set("Authorization", auth)
	}
	for _, h := range mcpClientHeaders {
		idx := strings.Index(h, ":")
		if idx <= 0 {
			return nil, fmt.Errorf("invalid --header %q (want 'Key: Value')", h)
		}
		key := strings.TrimSpace(h[:idx])
		val := strings.TrimSpace(h[idx+1:])
		if key == "" {
			return nil, fmt.Errorf("invalid --header %q (empty key)", h)
		}
		req.Header.Set(key, val)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		hint := ""
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			hint = " (token expired or invalid — re-run `deeporg cli setup`)"
		}
		return nil, fmt.Errorf("server returned HTTP %d%s: %s", resp.StatusCode, hint, strings.TrimSpace(string(respBody)))
	}

	if method == "" {
		if !json.Valid(respBody) {
			return nil, errors.New("expected a JSON response from the DeepORG CLI API")
		}
		return respBody, nil
	}
	return extractJSONRPCPayload(respBody, resp.Header.Get("Content-Type"))
}
