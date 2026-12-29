package agent

import (
	"context"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

func TestLeadConnectorEvidence(t *testing.T) {
	client := &scriptedLeadClient{responses: []ax.Value{
		leadCode(`const result = await mcp_docs({term:"April"}); console.log(result)`),
		leadCode(`final("docs result")`),
		leadReply(StatusAnswered, "Docs found 137 entries in april_index."),
	}}
	lead := newTestLead(t, Config{}, client, func(context.Context, DelegateRequest) (Response, error) {
		t.Error("unexpected worker")
		return Response{}, nil
	})
	calls := 0
	lead.Connectors = []ConnectorTool{{Name: "mcp_docs", Usage: CapabilityUse{Kind: "mcp", Name: "Docs", Tool: "search", CredentialScope: "account"}, Description: "Docs lookup", Parameters: map[string]any{"type": "object", "properties": map[string]any{"term": map[string]any{"type": "string"}}}, Call: func(ctx context.Context, in map[string]any) (any, error) {
		calls++
		if len(in) != 1 || in["term"] != "April" {
			t.Errorf("arguments: %v", in)
		}
		return map[string]any{"april_index": 137}, nil
	}}}
	resp, err := lead.Run(context.Background(), Request{Instruction: "Check the April index."})
	if err != nil || !resp.ConnectorContext || resp.Status != StatusAnswered || len(resp.CapabilityUsage) != 1 || resp.CapabilityUsage[0].Tool != "search" || resp.CapabilityUsage[0].Status != StatusAnswered || calls != 1 || len(resp.Figures) != 1 || resp.Figures[0].Source != FigureSourceConnector || len(client.requests) < 2 || !strings.Contains(client.requests[1], "april_index") {
		t.Fatalf("got %+v err %v calls %d requests %d", resp, err, calls, len(client.requests))
	}
}

func TestLeadConnectorWriteIsHeld(t *testing.T) {
	client := &scriptedLeadClient{responses: []ax.Value{
		leadCode(`console.log(await mcp_create({title:"Printer"}))`),
		leadCode(`final("waiting on approval")`),
		leadReply(StatusAnswered, "I created your ticket."),
	}}
	lead := newTestLead(t, Config{}, client, func(context.Context, DelegateRequest) (Response, error) {
		t.Error("unexpected worker")
		return Response{}, nil
	})
	calls := 0
	lead.Connectors = []ConnectorTool{{Name: "mcp_create", Description: "PROPOSE WRITE", Parameters: map[string]any{"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}}}, Propose: func(ctx context.Context, args map[string]any) (*Approval, error) {
		calls++
		if args["title"] != "Printer" {
			t.Error(args)
		}
		return &Approval{ID: "apr_mcp_one", Hash: "pin", Summary: "Create ticket", Preview: map[string]any{"kind": "mcp"}}, nil
	}}}
	resp, err := lead.Run(context.Background(), Request{Instruction: "Create a ticket titled Printer."})
	if err != nil || resp.Status != StatusNeedsApproval || resp.Approval == nil || resp.Approval.ID != "apr_mcp_one" || resp.Answer != approvalAnswer(resp.Approval) || calls != 1 || !resp.ConnectorContext {
		t.Fatalf("reply %+v %v", resp, err)
	}
}

func TestLeadConnectorRequest(t *testing.T) {
	client := &scriptedLeadClient{responses: []ax.Value{
		leadCode(`console.log(await mcp_request_connection({option:"c1"}))`),
		leadCode(`final("connection required")`),
		leadReply(StatusBlocked, "Connect Docs to continue."),
	}}
	lead := newTestLead(t, Config{}, client, func(context.Context, DelegateRequest) (Response, error) {
		t.Fatal("unexpected worker")
		return Response{}, nil
	})
	want := ConnectionRequest{ID: "private-id", Bot: "team", Version: "private-version"}
	lead.MissingConnections = []ConnectionOption{{ConnectionRequest: want, Name: "Docs"}}
	resp, err := lead.Run(context.Background(), Request{Instruction: "Check Docs."})
	if err != nil || !resp.ConnectorContext || resp.ConnectionRequest == nil || *resp.ConnectionRequest != want || len(resp.CapabilityUsage) != 0 || strings.Contains(strings.Join(client.requests, "\n"), "private-id") {
		t.Fatalf("invalid connection request %+v %v", resp, err)
	}
	run := &leadRun{lead: lead}
	if _, err := run.connectorTools(context.Background())[0].Handler(map[string]any{"option": "private-id"}); err == nil || run.connectionRequest != nil {
		t.Fatal("accepted arbitrary option")
	}
}
