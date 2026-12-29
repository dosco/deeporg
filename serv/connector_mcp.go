package serv

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

const maxConnectorResponse = 1 << 20

func connectorURL(raw string) bool {
	if _, err := ax.AxMCPValidateEndpoint(raw, nil); err != nil {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && u.Fragment == "" && !strings.Contains(u.Host, "%") && len(raw) <= 2048
}

// Validate the address again at dial time, including OAuth discovery and
// token requests. Never follow redirects or forward incoming console headers.
var connectorHTTP = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: connectorTransport{&http.Transport{
		MaxResponseHeaderBytes: 64 << 10, IdleConnTimeout: 30 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ip, err := resolveWebhookDialIP(ctx, host, nil)
			if err != nil || validatePublicIP(ip, "connector") != nil {
				return nil, errConnector
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		},
	}},
}

type connectorTransport struct{ http.RoundTripper }

func (t connectorTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !connectorURL(req.URL.String()) {
		return nil, errConnector
	}
	resp, err := t.RoundTripper.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = http.MaxBytesReader(nil, resp.Body, maxConnectorResponse)
	return resp, nil
}

// An approved external write must survive SDK serialization unchanged.
type approvedConnectorCall struct {
	tool, arguments string
}

func (c approvedConnectorCall) matches(wire string) bool {
	var request struct {
		Params struct {
			Name      string
			Arguments map[string]any
		}
	}
	dec := json.NewDecoder(strings.NewReader(wire))
	dec.UseNumber()
	if dec.Decode(&request) != nil || request.Params.Name != c.tool {
		return false
	}
	raw, err := json.Marshal(request.Params.Arguments)
	return err == nil && string(raw) == c.arguments
}

// Ax owns MCP negotiation, session headers, discovery, pagination and calls.
// Its built-in transport has a private HTTP client. Route every request through
// the same bounded client as OAuth and keep sessions local to a single call.
type connectorRPC struct {
	*ax.AxMCPStreamableHTTPTransport
	ctx          context.Context
	http         *http.Client
	unauthorized atomic.Bool
	timedOut     atomic.Bool
	called       atomic.Bool
}

// A stateful MCP session lasts for one discovery or lookup. Ax closes
// its local streams, and this transport also releases the server session.
func (t *connectorRPC) Close() error {
	defer t.AxMCPStreamableHTTPTransport.Close()
	if t.SessionID == "" || t.Era == "modern" {
		return nil
	}
	ctx, cancel := context.WithTimeout(t.ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, t.Endpoint, nil)
	if err != nil {
		return err
	}
	for k, v := range t.BuildHeaders(nil, true) {
		req.Header.Set(k, v)
	}
	t.SessionID = ""
	res, err := t.http.Do(req)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

func (t *connectorRPC) StartListening() error                   { return nil }
func (t *connectorRPC) EraCacheKey() string                     { return "" }
func (t *connectorRPC) SendNotification(m map[string]any) error { _, err := t.Send(m); return err }
func (t *connectorRPC) SendResponse(m map[string]any) error     { return t.SendNotification(m) }
func (t *connectorRPC) Send(m map[string]any) (map[string]any, error) {
	return t.SendWithHeaders(m, nil)
}
func (t *connectorRPC) SendWithHeaders(m map[string]any, h map[string]string) (map[string]any, error) {
	return t.SendWithContext(t.ctx, m, h)
}
func (t *connectorRPC) SendWithContext(_ context.Context, m map[string]any, h map[string]string) (map[string]any, error) {
	method, _ := m["method"].(string)
	// A session is opened for one operation. Never retry an ambiguous effect.
	if method == "tools/call" && !t.called.CompareAndSwap(false, true) {
		return nil, errConnector
	}
	// The Ax wire encoder removes the runtime's internal key ordering metadata.
	wire := ax.AxMCPStdioEncode(m)
	if approved, ok := t.ctx.Value(approvedConnectorCall{}).(approvedConnectorCall); ok && method == "tools/call" && !approved.matches(wire) {
		return nil, errConnector
	}
	req, err := http.NewRequestWithContext(t.ctx, http.MethodPost, t.Endpoint, strings.NewReader(wire))
	if err != nil {
		return nil, err
	}
	extra := map[string]any{}
	for k, v := range h {
		if strings.HasPrefix(strings.ToLower(k), "mcp-param-") {
			extra[k] = v
		}
	}
	for k, v := range t.BuildHeaders(map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}, method != "initialize", method, m["params"], extra) {
		req.Header.Set(k, v)
	}
	res, err := t.http.Do(req)
	if err != nil {
		if connectorTimedOut(err) {
			t.timedOut.Store(true)
		}
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusRequestTimeout || res.StatusCode == http.StatusGatewayTimeout {
		t.timedOut.Store(true)
	}
	if res.StatusCode == http.StatusUnauthorized {
		t.unauthorized.Store(true)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, errConnector
	}
	if id := res.Header.Get("Mcp-Session-Id"); id != "" && method == "initialize" && t.Era != "modern" {
		t.SessionID = id
	}
	if m["id"] == nil {
		return map[string]any{}, nil
	}
	var out map[string]any
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		out, err = connectorSSE(res.Body, m["id"])
	} else {
		err = json.NewDecoder(res.Body).Decode(&out)
	}
	if connectorTimedOut(err) {
		t.timedOut.Store(true)
	}
	if err != nil || fmt.Sprint(out["id"]) != fmt.Sprint(m["id"]) {
		return nil, errConnector
	}
	// Stateful servers can answer discovery while advertising only the
	// initialize-based protocol. Let Ax take its legacy negotiation path
	// before sending any catalog requests with an unsupported version.
	if method == "server/discover" {
		result, _ := out["result"].(map[string]any)
		if versions, ok := result["supportedVersions"].([]any); ok && !slices.Contains(versions, any(t.ProtocolVersion)) {
			return nil, errConnector
		}
	}
	return out, nil
}

func connectorSSE(body io.Reader, id any) (map[string]any, error) {
	scan := bufio.NewScanner(body)
	scan.Buffer(nil, maxConnectorResponse)
	var data strings.Builder
	for scan.Scan() {
		line := scan.Text()
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data.WriteString(strings.TrimPrefix(v, " "))
			data.WriteByte('\n')
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		var out map[string]any
		if json.Unmarshal([]byte(data.String()), &out) == nil && fmt.Sprint(out["id"]) == fmt.Sprint(id) {
			return out, nil
		}
		data.Reset()
	}
	if connectorTimedOut(scan.Err()) {
		return nil, context.DeadlineExceeded
	}
	return nil, errConnector
}

func connectorTimedOut(err error) bool {
	if err == nil {
		return false
	}
	var networkErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkErr) && networkErr.Timeout()
}

var connectorToolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

type connectorClient struct {
	*ax.AxMCPClient
	rpc *connectorRPC
}

func (c *connectorClient) failure(ctx context.Context) error {
	if c.rpc.timedOut.Load() {
		return context.DeadlineExceeded
	}
	if c.rpc.unauthorized.Load() {
		return errSignInRequired
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errConnector
}

func openConnector(ctx context.Context, httpClient *http.Client, v extensionView, g connectorGrant) (*connectorClient, []connectorTool, error) {
	opts := map[string]any{}
	if v.Auth != "none" {
		if !g.Token.Valid() {
			return nil, nil, errSignInRequired
		}
		opts["authorization"] = "Bearer " + g.Token.AccessToken
	}
	if !connectorURL(v.URL) {
		return nil, nil, errConnector
	}
	transport, err := ax.NewAxMCPStreamableHTTPTransport(v.URL, opts)
	if err != nil {
		return nil, nil, errConnector
	}
	rpc := &connectorRPC{AxMCPStreamableHTTPTransport: transport, ctx: ctx, http: httpClient}
	client := &connectorClient{ax.NewAxMCPClient(rpc, map[string]any{"maxPaginationPages": 8, "maxTaskPolls": 4}), rpc}
	if err := client.Init(); err != nil {
		client.Close()
		return nil, nil, client.failure(ctx)
	}
	var catalog []connectorTool
	seen := map[string]bool{}
	for _, spec := range client.Tools() {
		name, _ := spec["name"].(string)
		if seen[name] {
			client.Close()
			return nil, nil, errConnector
		}
		seen[name] = true
		annotations, _ := spec["annotations"].(map[string]any)
		schema, _ := spec["inputSchema"].(map[string]any)
		desc, _ := spec["description"].(string)
		write := annotations["readOnlyHint"] != true || annotations["destructiveHint"] == true
		if write && v.WriteMode != "approval" || !connectorToolName.MatchString(name) || schema["type"] != "object" {
			continue
		}
		tool := connectorTool{Write: write, Name: name, Description: truncateUTF8(desc, 512), Input: schema}
		if write {
			full, err := json.Marshal(spec)
			if err != nil {
				continue
			}
			tool.WriteSpec = hashString(string(full))
		}
		raw, err := json.Marshal(tool)
		if err != nil || len(raw) > 16<<10 || g.Token != nil && strings.Contains(string(raw), g.Token.AccessToken) {
			continue
		}
		catalog = append(catalog, tool)
		if len(catalog) >= 100 {
			break
		}
	}
	return client, catalog, nil
}

// Re-discover on use. A changed schema, description or read-only hint needs
// fresh consent. Do not pass server instructions or resource links to the lead.
func callConnector(ctx context.Context, httpClient *http.Client, v extensionView, g connectorGrant, tool connectorTool, args map[string]any, current func() bool) (any, error) {
	if tool.Write || !v.permitsTool(tool.Name) || !slices.Contains(g.Tools, tool.Name) {
		return nil, errConnector
	}
	client, catalog, err := openConnector(ctx, httpClient, v, g)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	if !slices.ContainsFunc(catalog, func(t connectorTool) bool { return reflect.DeepEqual(t, tool) }) {
		return nil, errToolsChanged
	}
	if !current() {
		return nil, errSkillChanged
	}
	out, err := client.CallToolWithContext(ctx, tool.Name, args)
	if !current() {
		return nil, errSkillChanged
	}
	if err != nil || out["isError"] == true {
		return nil, client.failure(ctx)
	}
	value := out["structuredContent"]
	if value == nil {
		var texts []string
		items, _ := out["content"].([]any)
		for _, item := range items {
			obj, _ := item.(map[string]any)
			if text, ok := obj["text"].(string); ok && obj["type"] == "text" {
				texts = append(texts, text)
			}
		}
		if len(texts) == 0 {
			return nil, errConnector
		}
		value = strings.Join(texts, "\n")
	}
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 32<<10 || g.Token != nil && strings.Contains(string(raw), g.Token.AccessToken) {
		return nil, errConnector
	}
	return value, nil
}
