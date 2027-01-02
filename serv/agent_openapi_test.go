package serv

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/invopop/jsonschema"
	schemavalidator "github.com/santhosh-tekuri/jsonschema/v6"
)

// The agent API's OpenAPI description is generated from the Go types it
// serves, with their doc comments, and checked in as agent.openapi.json (the
// same pattern as config.schema.json). This test regenerates it and fails when
// the checked-in file is stale:
//
//	make agent-openapi
var updateAgentOpenAPI = flag.Bool("update-agent-openapi", false, "rewrite serv/agent.openapi.json")

const agentOpenAPIFile = "agent.openapi.json"

func TestAgentOpenAPIIsCurrent(t *testing.T) {
	got := generateAgentOpenAPI(t)
	if *updateAgentOpenAPI {
		if err := os.WriteFile(agentOpenAPIFile, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !bytes.Equal(got, agentOpenAPISpec) {
		t.Fatalf("%s is stale: the agent API types changed. Run `make agent-openapi` and commit the result.", agentOpenAPIFile)
	}
}

// agentRequestDoc is the POST /api/v1/agent body: the agent request plus the
// service-level thread and metric choice fields.
type agentRequestDoc struct {
	gjagent.Request
	agentThreadRef
}

// Each schema name a reflected Go type gets in components.schemas.
var agentOpenAPITypeNames = map[reflect.Type]string{
	reflect.TypeOf(conversationPrivateAsk{}):   "AgentConversationPrivateAsk",
	reflect.TypeOf(conversationPrivateTurn{}):  "AgentConversationPrivateTurn",
	reflect.TypeOf(conversationPrivateReply{}): "AgentConversationPrivateReply",
	reflect.TypeOf(conversationSend{}):         "AgentConversationSend",
	reflect.TypeOf(conversationReceipt{}):      "AgentConversationReceipt",
	reflect.TypeOf(conversationView{}):         "AgentConversation",
	reflect.TypeOf(collaborationVisibility{}):  "AgentCollaborationVisibility",
	reflect.TypeOf(conversationBot{}):          "AgentConversationBot",
	reflect.TypeOf(conversationBotChange{}):    "AgentConversationBotChange",
	reflect.TypeOf(conversationMember{}):       "AgentConversationMember",
	reflect.TypeOf(conversationMessage{}):      "AgentConversationMessage",
	reflect.TypeOf(conversationRequestView{}):  "AgentConversationRequest",
	reflect.TypeOf(botConfig{}):                "AgentBotConfig",
	reflect.TypeOf(extensionDefinition{}):      "AgentCapabilityTemplate",
	reflect.TypeOf(capabilityKind{}):           "AgentCapabilityKind",
	reflect.TypeOf(capabilityRule{}):           "AgentCapabilityRule",
	reflect.TypeOf(connectorHealth{}):          "AgentConnectorHealth",
	reflect.TypeOf(capabilityActivity{}):       "AgentCapabilityActivity",
	reflect.TypeOf(capabilityEvent{}):          "AgentCapabilityEvent",
	reflect.TypeOf(capabilityConnection{}):     "AgentCapabilityConnection",
	reflect.TypeOf(capabilityConnections{}):    "AgentCapabilityConnections",
	reflect.TypeOf(effectiveAccess{}):          "AgentEffectiveAccess",
	reflect.TypeOf(accessItem{}):               "AgentAccessItem",
	reflect.TypeOf(extensionCommand{}):         "AgentExtensionCommand",
	reflect.TypeOf(extensionDirectory{}):       "AgentExtensionDirectory",
	reflect.TypeOf(extensionView{}):            "AgentExtensionView",
	reflect.TypeOf(connectorSignIn{}):          "AgentConnectorSignIn",

	reflect.TypeOf(gjagent.DocumentMaintenance{}): "AgentDocumentMaintenance",
	reflect.TypeOf(documentCheckpointInfo{}):      "AgentDocumentCheckpoint",

	reflect.TypeOf(guideView{}):                 "AgentGuideView",
	reflect.TypeOf(guideInput{}):                "AgentGuideInput",
	reflect.TypeOf(legacyView{}):                "AgentLegacyView",
	reflect.TypeOf(legacyEdit{}):                "AgentLegacyEdit",
	reflect.TypeOf(definitionCommand{}):         "AgentDefinitionCommand",
	reflect.TypeOf(definitionView{}):            "AgentDefinitionView",
	reflect.TypeOf(operatingEdit{}):             "AgentOperatingEdit",
	reflect.TypeOf(operatingView{}):             "AgentOperatingView",
	reflect.TypeOf(publicationManagementView{}): "AgentBotPublication",
	reflect.TypeOf(managedPublication{}):        "AgentPublicationRevision",
	reflect.TypeOf(skillAudience{}):             "AgentPublicationAudience",
	reflect.TypeOf(skillTargetAccount{}):        "AgentPublicationAccount",
	reflect.TypeOf(skillTargetLabel{}):          "AgentPublicationLabel",
	reflect.TypeOf(botCheck{}):                  "AgentBotCheck",
	reflect.TypeOf(agentRequestDoc{}):           "AgentRequest",
	reflect.TypeOf(planInspection{}):            "PlanInspection",
	reflect.TypeOf(planInspectionView{}):        "PlanInspectionView",
	reflect.TypeOf(gjagent.Response{}):          "AgentResponse",
	reflect.TypeOf(threadAgentResponse{}):       "AgentThreadResponse",
	reflect.TypeOf(agentStatusResponse{}):       "AgentStatus",
	reflect.TypeOf(gjagent.ReviewProposal{}):    "AgentReviewProposal",
	reflect.TypeOf(documentChatRequest{}):       "AgentDocumentChatRequest",
	reflect.TypeOf(gjagent.DocumentSelection{}): "AgentDocumentSelection",
	reflect.TypeOf(documentPosition{}):          "AgentDocumentPosition",
	reflect.TypeOf(gjagent.DocumentReportRef{}): "AgentDocumentReportRef",
	reflect.TypeOf(reportWindow{}):              "AgentReportWindow",
	reflect.TypeOf(reportReview{}):              "AgentReportReview",
	reflect.TypeOf(reportUpdate{}):              "AgentReportUpdate",
	reflect.TypeOf(reportRule{}):                "AgentReportRule",
	reflect.TypeOf(documentChange{}):            "AgentDocumentChange",
	reflect.TypeOf(documentReplayRequest{}):     "AgentDocumentReplayRequest",
	reflect.TypeOf(documentReplay{}):            "AgentDocumentReplay",
	reflect.TypeOf(replayPoint{}):               "AgentReplayPoint",
	reflect.TypeOf(replayChange{}):              "AgentReplayChange",
	reflect.TypeOf(documentCommand{}):           "AgentDocumentCommand",
	reflect.TypeOf(documentActionReceipt{}):     "AgentDocumentActionReceipt",
	reflect.TypeOf(documentPageResult{}):        "AgentDocumentPage",
	reflect.TypeOf(documentPlanMetric{}):        "AgentDocumentPlanMetric",
	reflect.TypeOf(documentPlanResult{}):        "AgentDocumentPlanResult",
	reflect.TypeOf(documentPlanChoice{}):        "AgentDocumentPlanChoice",
	reflect.TypeOf(documentPlanStep{}):          "AgentDocumentPlanStep",
	reflect.TypeOf(documentView{}):              "AgentDocumentView",
	reflect.TypeOf(documentStatus{}):            "AgentDocumentStatus",
	reflect.TypeOf(documentAudience{}):          "AgentDocumentAudience",
	reflect.TypeOf(documentRecipient{}):         "AgentDocumentRecipient",
	reflect.TypeOf(documentShareChange{}):       "AgentDocumentShareChange",
	reflect.TypeOf(documentAccess{}):            "AgentDocumentAccess",
	reflect.TypeOf(documentSummary{}):           "AgentDocumentSummary",
	reflect.TypeOf(metricView{}):                "AgentMetric",
	reflect.TypeOf(metricSuggestion{}):          "AgentMetricSuggestion",
	reflect.TypeOf(metricReview{}):              "AgentMetricReview",
	reflect.TypeOf(metricDefaultView{}):         "AgentMetricDefault",
	reflect.TypeOf(metricEndorsement{}):         "AgentMetricEndorsement",
	reflect.TypeOf(metricCommand{}):             "AgentMetricCommand",
	reflect.TypeOf(gjagent.CapabilityUse{}):     "AgentCapabilityUse",
	reflect.TypeOf(gjagent.ConnectionRequest{}): "AgentConnectionRequest",
	reflect.TypeOf(gjagent.ActionEvent{}):       "AgentActionEvent",
	reflect.TypeOf(experienceResponse{}):        "AgentExperience",
	reflect.TypeOf(experienceSummaryResponse{}): "AgentExperienceSummary",
	reflect.TypeOf(experiencePage{}):            "AgentExperiencePage",
}

func generateAgentOpenAPI(t *testing.T) []byte {
	t.Helper()
	r := &jsonschema.Reflector{
		RequiredFromJSONSchemaTags: true,
		Namer: func(rt reflect.Type) string {
			if name, ok := agentOpenAPITypeNames[rt]; ok {
				return name
			}
			// Prefix every other type so it cannot collide with the REST
			// schemas generated from the database (a "users" table, say).
			if rt.Name() == "" || strings.HasPrefix(rt.Name(), "Agent") {
				return rt.Name()
			}
			return "Agent" + rt.Name()
		},
	}
	// AddGoComments keys comments by path.Join(base, dir), so each module is
	// walked from its own directory: "../agent" would key them under
	// .../agent/agent and match nothing.
	for _, m := range []struct{ pkg, dir string }{
		{"github.com/dosco/graphjin/agent/v4", "../agent"},
		{"github.com/dosco/graphjin/serv/v4", "../serv"},
	} {
		t.Chdir(m.dir)
		if err := r.AddGoComments(m.pkg, "."); err != nil {
			t.Fatalf("comments %s: %v", m.dir, err)
		}
	}

	schemas := map[string]any{}
	for rt := range agentOpenAPITypeNames {
		reflected := r.ReflectFromType(rt)
		raw, err := json.Marshal(reflected)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		for name, def := range mapFromAny(doc["$defs"]) {
			schemas[name] = def
		}
	}
	// Account IDs are encoded as decimal strings on the wire.
	for name, field := range map[string]string{"AgentPublicationAudience": "account_id", "AgentPublicationAccount": "id"} {
		mapFromAny(mapFromAny(schemas[name])["properties"])[field] = prop("string", "Account ID as a decimal string.")
	}
	// The reply contract's statuses (agent/reply.go).
	statuses := []any{gjagent.StatusAnswered, gjagent.StatusNeedsClarification, gjagent.StatusNeedsApproval, gjagent.StatusBlocked, gjagent.StatusError}
	for _, name := range []string{"AgentResponse", "AgentThreadResponse"} {
		if status := mapFromAny(mapFromAny(mapFromAny(schemas[name])["properties"])["status"]); status != nil {
			status["enum"] = statuses
		}
	}
	// The status endpoint echoes these config blocks as written, and zero
	// means "use the default" there; their minimum/maximum/enum tags check
	// config input, not what the endpoint returns.
	for _, name := range []string{"AgentSelectionConfig", "AgentRateLimitConfig"} {
		for _, field := range mapFromAny(mapFromAny(schemas[name])["properties"]) {
			for _, keyword := range []string{"minimum", "maximum", "enum"} {
				delete(mapFromAny(field), keyword)
			}
		}
	}
	for name, schema := range agentOpenAPIRowSchemas() {
		schemas[name] = schema
	}

	doc := map[string]any{
		"paths":      agentOpenAPIPaths(),
		"components": map[string]any{"schemas": schemas},
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "Kind suggests a form") {
		t.Fatal("agent doc comments did not reach the schemas")
	}
	out = bytes.ReplaceAll(out, []byte(`"#/$defs/`), []byte(`"#/components/schemas/`))
	return append(out, '\n')
}

func ref(name string) map[string]any { return map[string]any{"$ref": "#/components/schemas/" + name} }

func jsonContent(schema any) map[string]any {
	return map[string]any{"application/json": map[string]any{"schema": schema}}
}

func jsonResponse(description string, schema any) map[string]any {
	return map[string]any{"description": description, "content": jsonContent(schema)}
}

func objectOf(properties map[string]any, required ...string) map[string]any {
	out := map[string]any{"type": "object", "properties": properties}
	if len(required) != 0 {
		out["required"] = required
	}
	return out
}

func prop(typ, description string) map[string]any {
	return map[string]any{"type": typ, "description": description}
}

func arrayOf(items any) map[string]any { return map[string]any{"type": "array", "items": items} }

func errorBody() map[string]any {
	return objectOf(map[string]any{"error": prop("string", "What went wrong.")}, "error")
}

func pathParam(name, description string) map[string]any {
	return map[string]any{"name": name, "in": "path", "required": true, "description": description, "schema": map[string]any{"type": "string"}}
}

const agentSSEDescription = "With `Accept: text/event-stream` the turn streams as server-sent events: " +
	"`run` ({thread_id, run_id}, threaded turns only), `action` (AgentActionEvent, one per tool step), " +
	"`delta` (AgentDeltaEvent, the reply text as it is written; not stored, so a reconnecting client never sees it), " +
	"`result` (the final AgentResponse, authoritative), `complete` ({status}) and `error` ({error})."

// agentOpenAPIPaths describes every agent route. x-graphjin-feature names the
// switch a path needs; the served spec keeps only the paths that are on.
func agentOpenAPIPaths() map[string]any {
	agentTag := []string{"agent"}
	permissionChatResponses := map[string]any{
		"200": jsonResponse("Access review or durable Inbox status.", objectOf(map[string]any{
			"status":   prop("string", "Draft, stale or Inbox approval status."),
			"review":   prop("object", "Original access preview, subject to current access."),
			"approval": prop("object", "Pending approval and decision hash for an eligible approver."),
		}, "status")),
		"400": jsonResponse("Invalid card position or request body.", errorBody()),
		"404": jsonResponse("Chat review or account unavailable.", errorBody()),
		"409": jsonResponse("The request could not be verified.", errorBody()),
	}
	history := objectOf(map[string]any{
		"head": prop("integer", "Latest revision"), "captures": arrayOf(prop("object", "Frozen report reference")),
		"has_older": prop("boolean", "More captures before this page"), "has_newer": prop("boolean", "More captures after this page"),
		"dated_metrics": arrayOf(prop("string", "Metric block ID")), "schedule": prop("object", "Current schedule and recipients"),
		"can_schedule": prop("boolean", "The owner can schedule a report from the current revision"),
		"maintenance":  ref("AgentDocumentMaintenance"), "can_review_edits": prop("boolean", "The owner can hold agent edits for approval"),
	}, "head", "captures")
	proposal := objectOf(map[string]any{
		"before": ref("AgentWorkDocument"), "after": ref("AgentWorkDocument"), "checkpoint": ref("AgentDocumentCheckpoint"), "hash": prop("string", "Approval hash for these definitions"),
	}, "before", "after", "checkpoint", "hash")
	timeline := objectOf(map[string]any{"head": prop("integer", "Current revision"), "points": arrayOf(prop("object", "Authorized revision or checkpoint")), "next_capture": prop("string", "Cursor for older reports"), "next_revision": prop("string", "Cursor for older definitions")}, "head", "points")
	documentInput := jsonContent(ref("AgentDocumentCommand"))
	documentInput[documentUploadType] = documentInput["application/json"]
	fileData := objectOf(map[string]any{"data": prop("string", "Base64-encoded attachment")}, "data")
	member := objectOf(map[string]any{"member": prop("string", "Account member ID")}, "member")
	documentContent := jsonContent(map[string]any{"oneOf": []any{ref("AgentDocumentView"), ref("AgentDocumentActionReceipt"), ref("AgentDocumentPage"), ref("AgentDocumentAudience"), ref("AgentCollaborationVisibility"), ref("AgentDocumentStatus"), ref("AgentDocumentReplay"), ref("AgentDocumentPlanResult"), arrayOf(ref("AgentDocumentPlanMetric")), fileData, member, history, proposal, timeline}})
	documentContent["text/event-stream"] = map[string]any{"schema": prop("string", "Subscribe for query invalidations or collaborate for presence frames containing session, head and active cursors. Owners can also receive agent activity and the latest capture id. Read content through live.")}
	body := func(schema any) map[string]any {
		return map[string]any{"required": true, "content": jsonContent(schema)}
	}
	text := func(description string) map[string]any { return prop("string", description) }
	botID := []any{pathParam("profile_id", "The agent_profile artifact ID.")}
	revision := prop("integer", "Exact revision being reviewed.")
	shareThread := map[string]any{"name": "thread", "in": "query", "required": true, "schema": prop("string", "The thread ID.")}
	shareMode := map[string]any{"enum": []string{"prefix", "summary", "full"}}
	shareIssue := objectOf(map[string]any{
		"kind": prop("string", "Missing source, table, column or read rule, private context, or unverifiable audit."), "source": prop("string", "Source name."), "schema": prop("string", "Schema name."), "table": prop("string", "Table name."), "column": prop("string", "Column name."),
	}, "kind")
	shareStep := objectOf(map[string]any{"through": prop("integer", "Reply sequence."), "sources": arrayOf(prop("string", "Table used by the reply.")), "issue": shareIssue}, "through")
	shareEvent := objectOf(map[string]any{
		"at": prop("string", "Decision time."), "action": prop("string", "Share, replace or revoke."), "actor": prop("string", "Creator membership."), "member": prop("string", "Recipient membership."), "label": prop("string", "Recipient label."), "mode": shareMode, "through": prop("integer", "Approved cutoff."), "readable_through": prop("integer", "Normal access cutoff."), "digest": prop("string", "Content fingerprint."), "policy": prop("string", "Access revision."),
	})
	shareMessages := arrayOf(objectOf(map[string]any{"seq": prop("integer", "Message sequence."), "role": prop("string", "The author role."), "content": prop("string", "Plain text.")}, "seq", "role", "content"))
	extensions := func(name string) map[string]any {
		return map[string]any{
			"x-graphjin-feature": "profiles",
			"get": map[string]any{"operationId": "get" + name, "tags": agentTag, "summary": "Read capabilities, activity or managed connections",
				"parameters": []any{
					map[string]any{"name": "view", "in": "query", "schema": map[string]any{"type": "string", "enum": []string{"activity", "connections"}}, "description": "Omit for the capability directory."},
					map[string]any{"name": "id", "in": "query", "schema": text("Connector ID for managed connections")},
					map[string]any{"name": "after", "in": "query", "schema": text("Next connection cursor")},
					map[string]any{"name": "before", "in": "query", "schema": text("Next activity cursor")},
				},
				"responses": map[string]any{"200": jsonResponse("Current directory or requested page", map[string]any{"oneOf": []any{ref("AgentExtensionDirectory"), ref("AgentCapabilityActivity"), ref("AgentCapabilityConnections")}})}},
			"post": map[string]any{"operationId": "change" + name, "tags": agentTag, "summary": "Manage lead extensions, recommendations and personal or shared connections", "description": "Only installation and account managers may enable MCP write tools on their definitions using write_mode approval. Use read to restore read-only access. Each write requires the chat owner's approval.", "requestBody": body(ref("AgentExtensionCommand")), "responses": map[string]any{"200": jsonResponse("OAuth redirect or check result", map[string]any{"oneOf": []any{ref("AgentConnectorSignIn"), objectOf(map[string]any{"status": text("Connection health")}, "status")}}), "201": jsonResponse("Created", objectOf(map[string]any{"id": text("Extension ID")}, "id")), "204": map[string]any{"description": "Saved"}, "409": jsonResponse("Definition or access changed", errorBody())}},
		}
	}
	operating := func(name, scope string) map[string]any {
		view := jsonResponse("Settings, inherited values and editable scopes", ref("AgentOperatingView"))
		path := map[string]any{
			"x-graphjin-feature": "operating_context",
			"get": map[string]any{
				"operationId": "get" + name, "tags": agentTag, "summary": "Read " + scope,
				"responses": map[string]any{"200": view, "403": jsonResponse("Unavailable", errorBody())},
			},
			"patch": map[string]any{
				"operationId": "edit" + name, "tags": agentTag, "summary": "Update " + scope,
				"description": "Send one editable scope, its revision and its complete values map. Omitted fields inherit their defaults. Installation edits also replace all source measures. Organization edits replace the summary and sections together. Omit the name when the account supplies it.",
				"requestBody": body(ref("AgentOperatingEdit")),
				"responses":   map[string]any{"200": view, "400": jsonResponse("Invalid settings", errorBody()), "403": jsonResponse("Access denied", errorBody()), "409": jsonResponse("Reload settings before editing", errorBody())},
			},
		}
		if name == "OperatingContext" {
			path["parameters"] = []any{map[string]any{"name": "label_id", "in": "query", "schema": prop("string", "Account access label ID."), "description": "Account admins can select a label to preview or edit label and label_profile. Send the current access_revision with each edit."}}
		}
		return path
	}
	return map[string]any{
		setupExtensions:                    extensions("SetupExtensions"),
		routeAgentProfiles + "/extensions": extensions("LeadExtensions"),
		routeOperating:                     operating("OperatingContext", "personal settings, account settings and organization profile"),
		setupOperating:                     operating("InstallationContext", "installation defaults and source measures"),
		routeGuide: map[string]any{
			"x-graphjin-feature": "operating_context",
			"parameters":         []any{map[string]any{"name": "titles", "in": "query", "schema": prop("string", "Use 1 to include authorized query and own document titles.")}},
			"get":                map[string]any{"operationId": "previewOperatingGuide", "tags": agentTag, "summary": "Preview setup metadata for the current membership", "responses": map[string]any{"200": jsonResponse("Setup preview", ref("AgentGuideView")), "403": jsonResponse("Unavailable", errorBody())}},
			"post":               map[string]any{"operationId": "draftOperatingGuide", "tags": agentTag, "summary": "Draft setup suggestions without saving", "requestBody": body(ref("AgentGuideInput")), "responses": map[string]any{"200": jsonResponse("Private draft", ref("AgentGuideView")), "403": jsonResponse("Unavailable", errorBody()), "409": jsonResponse("Preview changed", errorBody()), "503": jsonResponse("Draft unavailable", errorBody())}},
		},
		routeLegacyContext: map[string]any{
			"x-graphjin-feature": "operating_context",
			"get":                map[string]any{"operationId": "getLegacyContext", "tags": agentTag, "summary": "List private unclassified items owned by the active membership", "responses": map[string]any{"200": jsonResponse("Inventory", ref("AgentLegacyView")), "403": jsonResponse("Unavailable", errorBody())}},
			"post":               map[string]any{"operationId": "classifyLegacyContext", "tags": agentTag, "summary": "Assign one private item to the current label", "requestBody": body(ref("AgentLegacyEdit")), "responses": map[string]any{"200": jsonResponse("Remaining inventory", ref("AgentLegacyView")), "403": jsonResponse("Unavailable", errorBody()), "409": jsonResponse("Conflict", errorBody())}},
		},
		routeDefinitions: map[string]any{
			"x-graphjin-feature": "operating_context",
			"parameters": []any{map[string]any{"name": "card_id", "in": "query", "schema": prop("string", "Visible table or column ID for catalog edits.")}, map[string]any{"name": "community", "in": "query", "schema": prop("string", "Use 1 for reviewed community entries without a card. Supply a category, name and meaning.")}, map[string]any{"name": "quality", "in": "query", "schema": prop("string", "Use 1 without a card ID to check visible catalog definitions.")},
				map[string]any{"name": "history", "in": "query", "schema": prop("string", "Name of a publication on the selected card or in community knowledge.")},
				map[string]any{"name": "before", "in": "query", "schema": prop("integer", "Exclusive revision cursor from the previous history page.")}},
			"get":  map[string]any{"operationId": "getBusinessDefinitions", "tags": agentTag, "summary": "Read published definitions and eligible proposals for the active label", "responses": map[string]any{"200": jsonResponse("Definitions", ref("AgentDefinitionView")), "403": jsonResponse("Unavailable", errorBody())}},
			"post": map[string]any{"operationId": "changeBusinessDefinition", "tags": agentTag, "summary": "Draft, propose, review, publish, restore or verify shared knowledge", "requestBody": body(ref("AgentDefinitionCommand")), "responses": map[string]any{"200": jsonResponse("Updated definitions", ref("AgentDefinitionView")), "400": jsonResponse("Invalid definition", errorBody()), "403": jsonResponse("Unavailable", errorBody()), "409": jsonResponse("Reload before editing", errorBody())}},
		},
		routeAgent: map[string]any{
			"x-graphjin-feature": "agent",
			"post": map[string]any{
				"operationId": "askAgent",
				"tags":        agentTag,
				"summary":     "Ask the agent",
				"description": "Runs one agent turn. Without thread_id the call is stateless; with it the turn is stored in that thread and the reply carries thread_id and run_id. " + agentSSEDescription,
				"requestBody": map[string]any{"required": true, "content": jsonContent(ref("AgentRequest"))},
				"responses": map[string]any{
					"200": map[string]any{
						"description": "The agent's reply. Check status: answered, needs_clarification, needs_approval (approval holds the pending write), blocked (refusal says why) or error.",
						"content": map[string]any{
							"application/json":  map[string]any{"schema": map[string]any{"anyOf": []any{ref("AgentThreadResponse"), ref("AgentResponse")}}},
							"text/event-stream": map[string]any{"schema": prop("string", agentSSEDescription)},
						},
					},
					"400": jsonResponse("The body could not be read, or names a thread when threads are off.", ref("AgentResponse")),
					"404": jsonResponse("The agent is disabled.", ref("AgentResponse")),
				},
			},
		},
		routeAgentStatus: map[string]any{
			"x-graphjin-feature": "status",
			"get": map[string]any{
				"operationId": "getAgentStatus",
				"tags":        agentTag,
				"summary":     "Agent readiness and what the caller may do",
				"responses":   map[string]any{"200": jsonResponse("Readiness, model settings and the caller's capability profile.", ref("AgentStatus"))},
			},
		},
		routeConversations: map[string]any{
			"x-graphjin-feature": "conversations",
			"get": map[string]any{"operationId": "listConversations", "tags": agentTag, "summary": "List shared conversations for the selected membership",
				"responses": map[string]any{"200": jsonResponse("Visible conversations", objectOf(map[string]any{"conversations": arrayOf(ref("AgentConversation"))}, "conversations"))}},
			"post": map[string]any{"operationId": "createConversation", "tags": agentTag, "summary": "Start a shared conversation",
				"requestBody": body(objectOf(map[string]any{"title": text("Conversation title"), "recipients": arrayOf(text("Email or membership ID"))}, "title", "recipients")),
				"responses":   map[string]any{"201": jsonResponse("Created", ref("AgentConversation")), "422": jsonResponse("Invalid title or recipients", errorBody())}},
		},
		routeConversations + "/{thread_id}/visibility": map[string]any{
			"x-graphjin-feature": "conversations", "parameters": []any{pathParam("thread_id", "Shared conversation ID")},
			"get": map[string]any{"operationId": "getConversationVisibility", "tags": agentTag, "summary": "Check who can read a visible message now",
				"parameters": []any{map[string]any{"name": "message", "in": "query", "required": true, "schema": text("Message ID")}},
				"responses":  map[string]any{"200": jsonResponse("Current readers", ref("AgentCollaborationVisibility")), "404": jsonResponse("Unavailable", errorBody())}},
		},
		routeConversations + "/{thread_id}/messages": map[string]any{
			"x-graphjin-feature": "conversations", "parameters": []any{pathParam("thread_id", "Shared conversation ID")},
			"get": map[string]any{"operationId": "readConversation", "tags": agentTag, "summary": "Read an authorized window or newer messages",
				"parameters": []any{
					map[string]any{"name": "before", "in": "query", "schema": text("Exclusive earlier sequence")},
					map[string]any{"name": "after", "in": "query", "schema": text("Exclusive later sequence")},
					map[string]any{"name": "revision", "in": "query", "schema": text("Last applied request revision")},
					map[string]any{"name": "around", "in": "query", "schema": text("Visible message ID to locate")},
					map[string]any{"name": "verify", "in": "query", "schema": arrayOf(text("Loaded bot reply ID"))},
				},
				"responses": map[string]any{"200": jsonResponse("Authorized page", ref("AgentConversation")), "404": jsonResponse("Unavailable", errorBody())}},
			"post": map[string]any{"operationId": "sendConversationMessage", "tags": agentTag, "summary": "Commit a message and any addressed bot requests",
				"requestBody": body(ref("AgentConversationSend")), "responses": map[string]any{
					"201": jsonResponse("Committed", ref("AgentConversationReceipt")), "200": jsonResponse("Identical retry", ref("AgentConversationReceipt")),
					"409": jsonResponse("Audience or send conflict", errorBody()), "422": jsonResponse("Invalid message or target", errorBody()), "429": jsonResponse("Try again", errorBody()),
				}},
		},
		routeConversations + "/{thread_id}/private": map[string]any{
			"x-graphjin-feature": "conversations", "parameters": []any{pathParam("thread_id", "Shared conversation ID")},
			"get": map[string]any{"operationId": "readPrivateConversationReplies", "tags": agentTag, "summary": "Recheck and read the requester's own private answers",
				"parameters": []any{map[string]any{"name": "request", "in": "query", "required": true, "schema": arrayOf(text("Bot request ID, up to 80 per page"))},
					map[string]any{"name": "history", "in": "query", "schema": text("Repeat a single request ID to open its private follow-ups")}},
				"responses": map[string]any{"200": jsonResponse("Current private answers for these requests", arrayOf(ref("AgentConversationPrivateReply"))), "404": jsonResponse("Unavailable", errorBody())}},
			"post": map[string]any{"operationId": "askPrivateConversation", "tags": agentTag, "summary": "Ask a private follow-up as the original requester",
				"requestBody": body(ref("AgentConversationPrivateAsk")), "responses": map[string]any{"200": jsonResponse("Updated private discussion", ref("AgentConversationPrivateReply")), "404": jsonResponse("Unavailable", errorBody()), "409": jsonResponse("Discussion changed", errorBody()), "422": jsonResponse("Invalid question or no verified answer", errorBody())}},
		},
		routeConversations + "/{thread_id}/events": map[string]any{
			"x-graphjin-feature": "conversations", "parameters": []any{pathParam("thread_id", "Shared conversation ID")},
			"get": map[string]any{"operationId": "followConversation", "tags": agentTag, "summary": "Receive hints to check for updates",
				"responses": map[string]any{"200": map[string]any{"description": "Revision and access hints", "content": map[string]any{"text/event-stream": map[string]any{"schema": text("SSE frames")}}}, "404": jsonResponse("Unavailable", errorBody())}},
		},
		routeConversations + "/{thread_id}/bots": map[string]any{
			"x-graphjin-feature": "conversations", "parameters": []any{pathParam("thread_id", "Shared conversation ID")},
			"post": map[string]any{"operationId": "editConversationBots", "tags": agentTag, "summary": "Join, pause, resume or remove a bot using the current audience version",
				"description": "Use join, pause, resume or leave. For your own primary bot use the primary_bot_id from this conversation. Participation grants no data access.",
				"requestBody": body(ref("AgentConversationBotChange")),
				"responses":   map[string]any{"200": jsonResponse("Updated", objectOf(map[string]any{"updated": prop("boolean", "Change applied")})), "409": jsonResponse("Audience changed", errorBody()), "422": jsonResponse("Bot or action unavailable", errorBody())}},
		},
		routeConversations + "/{thread_id}/members": map[string]any{
			"x-graphjin-feature": "conversations", "parameters": []any{pathParam("thread_id", "Shared conversation ID")},
			"post": map[string]any{"operationId": "editConversationMembers", "tags": agentTag, "summary": "Invite or remove a member as the conversation owner",
				"requestBody": body(objectOf(map[string]any{"version": text("Expected audience version"), "recipient": text("Recipient"), "remove": prop("boolean", "Remove this membership")}, "version", "recipient")),
				"responses":   map[string]any{"200": jsonResponse("Updated", objectOf(map[string]any{"updated": prop("boolean", "Change applied")})), "409": jsonResponse("Audience changed", errorBody())}},
		},
		routeConversations + "/{thread_id}/seen": map[string]any{
			"x-graphjin-feature": "conversations", "parameters": []any{pathParam("thread_id", "Shared conversation ID")},
			"post": map[string]any{"operationId": "markConversationSeen", "tags": agentTag, "summary": "Advance the caller’s read position",
				"requestBody": body(objectOf(map[string]any{"through": text("Last seen sequence as a decimal string")}, "through")),
				"responses":   map[string]any{"200": jsonResponse("Acknowledged", objectOf(map[string]any{"seen": text("Acknowledged sequence")}))}},
		},
		routeConversations + "/{thread_id}/requests/{request_id}/stop": map[string]any{
			"x-graphjin-feature": "conversations", "parameters": []any{pathParam("thread_id", "Shared conversation ID"), pathParam("request_id", "Bot request ID")},
			"post": map[string]any{"operationId": "stopConversationRequest", "tags": agentTag, "summary": "Stop an unfinished request as its requester",
				"requestBody": body(objectOf(map[string]any{"version": text("Expected request version as a decimal string")}, "version")),
				"responses":   map[string]any{"200": jsonResponse("Stopped", objectOf(map[string]any{"stopped": prop("boolean", "Request stopped")})), "409": jsonResponse("Request changed", errorBody())}},
		},
		routeThreadShares: map[string]any{
			"x-graphjin-feature": "thread_shares",
			"get": map[string]any{
				"operationId": "readThreadShare", "tags": agentTag, "summary": "List recipients as the owner or open a read-only page as a recipient",
				"parameters": []any{shareThread,
					map[string]any{"name": "grant", "in": "query", "schema": prop("string", "Use the recipient link grant to read a shared page.")},
					map[string]any{"name": "after", "in": "query", "schema": prop("integer", "Last sequence on the previous page.")},
					map[string]any{"name": "version", "in": "query", "schema": prop("string", "Required with a nonzero after value.")}},
				"responses": map[string]any{
					"200": jsonResponse("The owner list or one page of up to 50 messages.", objectOf(map[string]any{
						"version": prop("string", "Audience revision."), "through": prop("integer", "Last approved sequence."), "messages": shareMessages, "summary": prop("string", "Creator-approved summary, on the final page only."), "history": map[string]any{"type": []string{"array", "null"}, "items": shareEvent},
						"recipients": map[string]any{"type": []string{"array", "null"}, "items": objectOf(map[string]any{
							"member": prop("string", "Membership ID."), "label": prop("string", "Recipient label."), "grant": prop("string", "Grant ID."), "through": prop("integer", "Last approved sequence."), "mode": shareMode, "readable_through": prop("integer", "Normal access cutoff for an exception."), "needs_review": prop("boolean", "Recheck this grant before it can be opened.")})},
					}, "version")),
					"404": jsonResponse("The share is unavailable.", errorBody()),
				},
			},
			"post": map[string]any{
				"operationId": "manageThreadShares", "tags": agentTag, "summary": "Check access, draft, preview, grant or revoke as the creator", "parameters": []any{shareThread},
				"requestBody": map[string]any{"required": true, "content": jsonContent(objectOf(map[string]any{
					"action": map[string]any{"enum": []string{"analyze", "draft", "preview", "share", "revoke"}}, "version": prop("string", "Version from the owner list."),
					"recipient": prop("string", "Local email address or membership ID."), "through": prop("integer", "Last assistant message sequence."),
					"mode": shareMode, "member": prop("string", "Recipient membership returned by analysis."), "summary": prop("string", "Draft or exact reviewed summary."), "approved": prop("boolean", "Required on share for full text or a summary outside normal access."), "instruction": prop("string", "Optional editing guidance for draft."),
					"analysis": prop("string", "Token from the matching access check. Required for draft."), "preview": prop("string", "Confirmation from the matching preview."), "grant": prop("string", "Grant ID to revoke."),
				}, "action", "version"))},
				"responses": map[string]any{
					"200": jsonResponse("Access analysis, summary, preview, recipient link or removal confirmation.", objectOf(map[string]any{
						"mode": shareMode, "summary": prop("string", "Draft or proposed summary."), "readable_through": prop("integer", "Last reply sequence within normal access."), "can_release": prop("boolean", "The creator may approve an exception."), "steps": arrayOf(shareStep), "stop": prop("string", "Reason an exception is unavailable."),
						"analysis": prop("string", "Access check token for the proposed exception."), "preview": prop("string", "Pass this value back with the share action."), "messages": shareMessages, "member": prop("string", "Membership ID."), "through": prop("integer", "Last sequence."), "link": prop("string", "Account-relative link."), "revoked": prop("boolean", "The recipient lost access."),
					})),
					"409": jsonResponse("Preview again after changes or settlement.", errorBody()),
					"422": jsonResponse("Ineligible conversation or recipient.", errorBody()),
				},
			},
		},
		routeAgentRuns + "{run_id}/events": map[string]any{
			"x-graphjin-feature": "threads",
			"get": map[string]any{
				"operationId": "streamAgentRunEvents",
				"tags":        agentTag,
				"summary":     "Follow a threaded run",
				"description": "Replays the run's stored events after Last-Event-ID (or ?after=N), then follows new ones until `complete`. Any replica can serve it. Events: `action`, `result`, `complete`, `error`; `delta` is live-only and never replayed.",
				"parameters": []any{
					pathParam("run_id", "The run id from the `run` event or a thread response."),
					map[string]any{"name": "after", "in": "query", "description": "Replay events after this sequence number.", "schema": map[string]any{"type": "integer"}},
					map[string]any{"name": "Last-Event-ID", "in": "header", "description": "Standard SSE resume; wins over ?after.", "schema": map[string]any{"type": "string"}},
				},
				"responses": map[string]any{
					"200": map[string]any{"description": "Server-sent events.", "content": map[string]any{"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}}}},
					"404": jsonResponse("No such run for this caller.", errorBody()),
				},
			},
		},
		routeAgentRuns + "{run_id}/cancel": map[string]any{
			"x-graphjin-feature": "threads",
			"post": map[string]any{
				"operationId": "cancelAgentRun",
				"tags":        agentTag,
				"summary":     "Cancel a threaded run on any replica",
				"parameters":  []any{pathParam("run_id", "The run to cancel.")},
				"responses": map[string]any{
					"202": jsonResponse("Cancel requested.", objectOf(map[string]any{"data": ref("AgentRun")}, "data")),
					"404": jsonResponse("No such run for this caller.", errorBody()),
				},
			},
		},
		routeAgentProfiles + "/publication": map[string]any{
			"x-graphjin-feature": "profiles",
			"get": map[string]any{
				"operationId": "getBotPublication", "tags": agentTag, "summary": "List bot recommendations and publishing audiences",
				"responses": map[string]any{"200": jsonResponse("Publication options for the caller.", ref("AgentBotPublication"))},
			},
			"post": map[string]any{
				"operationId": "changeBotPublication", "tags": agentTag, "summary": "Submit or review the specified bot revision",
				"requestBody": body(objectOf(map[string]any{
					"action": map[string]any{"type": "string", "enum": []string{"recommend", "withdraw", "publish", "decline", "unpublish"}},
					"id":     text("Bot or draft ID."), "revision": revision, "audiences": arrayOf(ref("AgentPublicationAudience")),
				}, "action", "id", "revision")),
				"responses": map[string]any{
					"204": map[string]any{"description": "Publication changed."},
					"409": jsonResponse("Revision or audience changed.", errorBody()),
					"422": jsonResponse("Invalid audience or missing pinned skill.", errorBody()),
				},
			},
		},
		routeAgentProfiles + "/{profile_id}/access": map[string]any{
			"x-graphjin-feature": "profiles",
			"get": map[string]any{
				"operationId": "getBotAccess", "tags": agentTag, "summary": "Preview your skills and connections in a web chat. Use default for the primary bot.",
				"parameters": append(botID, map[string]any{"name": "chat", "in": "query", "schema": text("Set to 1 for the chat view with available built-ins and connector IDs. Omits items outside your access label.")}),
				"responses": map[string]any{
					"200": jsonResponse("Effective access for the current member.", ref("AgentEffectiveAccess")),
					"403": jsonResponse("Access unavailable.", errorBody()),
					"404": jsonResponse("Bot unavailable.", errorBody()),
					"409": jsonResponse("Pinned skill unavailable.", errorBody()),
					"503": jsonResponse("Could not load access settings.", errorBody()),
				},
			},
		},
		routeAgentProfiles + "/{profile_id}/memory": map[string]any{
			"x-graphjin-feature": "profiles",
			"get": map[string]any{
				"operationId": "listBotMemories", "tags": agentTag, "summary": "List your private notes for a bot", "parameters": append(botID, map[string]any{"name": "choices", "in": "query", "schema": text("Set to 1 to include personal notes available for selection.")}),
				"responses": map[string]any{"200": jsonResponse("Your notes.", objectOf(map[string]any{
					"enabled": prop("boolean", "Whether memory is enabled."), "can_suggest": prop("boolean", "Whether a note can be proposed as bot knowledge."),
					"mode": text("off, private, selected or personal."), "selected": map[string]any{"type": []string{"array", "null"}, "items": text("Revision-bound selection key.")}, "choices": map[string]any{"type": []string{"array", "null"}, "items": prop("object", "Personal note with selection key.")},
					"memories": arrayOf(objectOf(map[string]any{"id": text("Note ID."), "content": text("Note."), "updated_at": text("RFC 3339.")})),
				}, "enabled"))},
			},
			"post": map[string]any{
				"operationId": "updateBotMemory", "tags": agentTag, "summary": "Save or forget a note, or set personal memory access for this bot", "parameters": botID,
				"requestBody": body(objectOf(map[string]any{"mode": map[string]any{"type": "string", "enum": []string{"private", "off", "selected", "personal"}}, "selected": arrayOf(text("Personal note selection key.")), "content": text("New note."), "forget": text("ID of a note to remove.")})),
				"responses":   map[string]any{"204": map[string]any{"description": "Memory updated."}},
			},
		},
		routeAgentProfiles + "/{profile_id}/test": map[string]any{
			"x-graphjin-feature": "profiles",
			"post": map[string]any{
				"operationId": "testBot", "tags": agentTag, "summary": "Test a bot revision without history or personal memory", "parameters": botID,
				"requestBody": body(objectOf(map[string]any{"question": text("Test question."), "revision": revision}, "question", "revision")),
				"responses": map[string]any{
					"200": jsonResponse("Read-only result.", objectOf(map[string]any{"status": text("Reply status."), "answer": text("Reply.")})),
					"409": jsonResponse("This version is unavailable.", errorBody()),
				},
			},
		},
		routeAgentProfiles + "/{thread_id}/draft": map[string]any{
			"x-graphjin-feature": "profiles",
			"post": map[string]any{
				"operationId": "draftBotFromChat", "tags": agentTag, "summary": "Draft a bot from your recent questions in a chat",
				"parameters": []any{pathParam("thread_id", "Your web chat ID.")}, "requestBody": body(objectOf(map[string]any{})),
				"responses": map[string]any{"200": jsonResponse("Editable draft. No bot has been saved.", objectOf(map[string]any{
					"name": text("Bot name."), "description": text("Summary."), "instructions": text("Standing instructions."), "goals": text("Goals."),
					"starters": arrayOf(text("Example question.")), "skill_ids": arrayOf(text("Visible skill used in the chat.")),
				}))},
			},
		},
		routeAgentProfiles + "/{profile_id}/thread": map[string]any{
			"x-graphjin-feature": "profiles",
			"get": map[string]any{
				"operationId": "getAgentProfileThread",
				"tags":        agentTag,
				"summary":     "The caller's home thread with a bot",
				"description": "Finds or creates the caller's thread in this account. Use default for the permanent Home conversation with the primary bot.",
				"parameters":  []any{pathParam("profile_id", "default or an agent_profile artifact ID.")},
				"responses": map[string]any{
					"200": jsonResponse("The home thread.", objectOf(map[string]any{"data": ref("AgentThread")}, "data")),
					"404": jsonResponse("No such profile visible to the caller.", errorBody()),
				},
			},
		},
		routeAgentApprovals: map[string]any{
			"x-graphjin-feature": "approvals",
			"get": map[string]any{
				"operationId": "listAgentApprovals",
				"tags":        agentTag,
				"summary":     "The caller's write approvals, newest first",
				"responses": map[string]any{
					"200": jsonResponse("Approvals.", objectOf(map[string]any{"approvals": arrayOf(ref("AgentApprovalRecord"))}, "approvals")),
				},
			},
		},
		routeAgentApprovals + "/{approval_id}": map[string]any{
			"x-graphjin-feature": "approvals",
			"parameters": []any{
				pathParam("approval_id", "The approval id from a needs_approval reply."),
				map[string]any{"name": "view", "in": "query", "schema": text("Use chat for a message-bound approval status or decision.")},
				map[string]any{"name": "thread", "in": "query", "schema": text("Required in chat view. The owner's private thread ID.")},
				map[string]any{"name": "message", "in": "query", "schema": text("Exact assistant message ID. Required for chat decisions. Omit on GET to resolve the original message.")},
			},
			"get": map[string]any{
				"operationId": "getAgentApproval",
				"tags":        agentTag,
				"summary":     "One write approval",
				"responses": map[string]any{
					"200": jsonResponse("The approval, or its current status and message location in chat view.", map[string]any{"oneOf": []any{
						ref("AgentApprovalRecord"), objectOf(map[string]any{
							"origin": objectOf(map[string]any{
								"thread": text("The private thread ID."), "message": text("The stored assistant message ID."),
								"seq": prop("integer", "Transcript sequence of the original approval card."),
							}, "thread", "message", "seq"),
							"status":           text("Current approval status."),
							"error":            text("Why the decision could not apply the change."),
							"can_decide":       prop("boolean", "Whether the current authority allows a decision."),
							"can_approve":      prop("boolean", "Whether current access allows approving the change."),
							"can_check_commit": prop("boolean", "Whether the current receipt supports checking a commit."),
							"outcome":          prop("object", "Recorded outcome check."),
						}, "origin", "status"), objectOf(map[string]any{"legacy": prop("boolean", "The approval uses its existing specialized card.")}, "legacy"),
					}}),
					"404": jsonResponse("No such approval for this caller.", errorBody()),
				},
			},
			"post": map[string]any{
				"operationId": "decideAgentApproval",
				"tags":        agentTag,
				"summary":     "Decide or reconcile a held write",
				"description": "Use the original approval hash. The owner may resume an approved goal after result.resumeAfter or use repair to review a replacement. An expired goal can only report prior commits. For an interrupted insert with result.canCheckCommit, check_commit reads the destination receipt without applying a change.",
				"requestBody": map[string]any{"required": true, "content": jsonContent(objectOf(map[string]any{
					"decision":        map[string]any{"type": "string", "enum": []any{"approve", "reject", "resume", "repair", "check_commit"}},
					"decision_reason": prop("string", "Optional owner explanation for approving or rejecting a scenario, up to 512 bytes."),
					"hash":            prop("string", "The approval's hash, binding the decision to the exact write."),
				}, "decision", "hash"))},
				"responses": map[string]any{
					"200": jsonResponse("The approval status is executed, failed, rejected or expired.", ref("AgentApprovalRecord")),
					"404": jsonResponse("No such approval for this caller.", errorBody()),
					"409": jsonResponse("The decision is stale, the attempt is still active or progress could not be confirmed.", errorBody()),
					"422": jsonResponse("The decision could not be applied.", errorBody()),
				},
			},
		},
		routeNotifications: map[string]any{
			"x-graphjin-feature": "notifications",
			"get": map[string]any{
				"operationId": "listNotifications",
				"tags":        []string{"notifications"},
				"summary":     "The caller's notifications, newest first",
				"description": "Changes waiting for approval, routine answers, stopped runs and task checks. Mark them seen here or through gj_notification(update: { seen }).",
				"parameters": []any{
					map[string]any{"name": "unseen", "in": "query", "description": "Only unseen ones.", "schema": map[string]any{"type": "string", "enum": []any{"1", "true"}}},
					map[string]any{"name": "limit", "in": "query", "description": "At most this many (default 50, max 200).", "schema": map[string]any{"type": "integer"}},
				},
				"responses": map[string]any{
					"200": jsonResponse("Notifications and the unseen count.", objectOf(map[string]any{
						"notifications": arrayOf(ref("AgentNotification")),
						"unseen_count":  prop("integer", "Unseen notifications in all."),
					}, "notifications", "unseen_count")),
					"401": jsonResponse("Notifications need a signed-in user.", errorBody()),
				},
			},
		},
		routeNotifications + "/seen": map[string]any{
			"x-graphjin-feature": "notifications",
			"post": map[string]any{
				"operationId": "markAllNotificationsSeen",
				"tags":        []string{"notifications"},
				"summary":     "Mark every unseen notification seen",
				"responses":   map[string]any{"200": jsonResponse("How many were marked.", objectOf(map[string]any{"marked": prop("integer", "Notifications marked seen.")}, "marked"))},
			},
		},
		routeNotifications + "/{notification_id}/seen": map[string]any{
			"x-graphjin-feature": "notifications",
			"post": map[string]any{
				"operationId": "markNotificationSeen",
				"tags":        []string{"notifications"},
				"summary":     "Mark one notification seen or unseen",
				"parameters":  []any{pathParam("notification_id", "The notification id.")},
				"requestBody": map[string]any{"content": jsonContent(objectOf(map[string]any{"seen": prop("boolean", "Default true; false marks it unseen.")}))},
				"responses": map[string]any{
					"200": jsonResponse("Marked.", objectOf(map[string]any{"id": prop("string", "The notification."), "seen": prop("boolean", "Its state now.")}, "id", "seen")),
					"404": jsonResponse("No such notification for this caller.", errorBody()),
				},
			},
		},
		routeNotifications + "/stream": map[string]any{
			"x-graphjin-feature": "notifications",
			"get": map[string]any{
				"operationId": "streamNotifications",
				"tags":        []string{"notifications"},
				"summary":     "Follow new notifications live",
				"description": "Server-sent events: `notification` (AgentNotification) for each one created after the cursor, and `count` ({unseen_count}) whenever the caller's unseen count changes. The event id is the notification's creation time in microseconds; resume with Last-Event-ID or ?after=. Without a cursor the stream starts now; list the backlog with GET /api/v1/notifications.",
				"parameters": []any{
					map[string]any{"name": "after", "in": "query", "description": "Resume after this event id.", "schema": map[string]any{"type": "integer"}},
					map[string]any{"name": "Last-Event-ID", "in": "header", "description": "Standard SSE resume; wins over ?after.", "schema": map[string]any{"type": "string"}},
				},
				"responses": map[string]any{"200": map[string]any{"description": "Server-sent events.", "content": map[string]any{"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}}}}},
			},
		},
		routeAgentReliability: map[string]any{
			"x-graphjin-feature": "approvals",
			"get": map[string]any{
				"operationId": "getAgentReliability",
				"tags":        agentTag,
				"summary":     "How the agent's changes turned out",
				"description": "The caller's changes whose outcome was checked (a change proposed with expect), tallied overall, per routine (watch), per saved agent and per kind of change.",
				"responses": map[string]any{
					"200": jsonResponse("The ledger.", objectOf(map[string]any{
						"overall":    ref("AgentReliabilityTally"),
						"by_routine": arrayOf(ref("AgentReliabilityTally")),
						"by_agent":   arrayOf(ref("AgentReliabilityTally")),
						"by_change":  arrayOf(ref("AgentReliabilityTally")),
					}, "overall", "by_routine", "by_agent", "by_change")),
					"401": jsonResponse("The ledger needs a signed-in user.", errorBody()),
				},
			},
		},
		routeAgentExperience: map[string]any{
			"x-graphjin-feature": "threads",
			"get": map[string]any{
				"operationId": "listAgentExperience",
				"tags":        agentTag,
				"summary":     "Past questions as tests",
				"description": "Admin only. Reads finished thread turns, newest first, and turns each question the lead asked the data agent into a test when the query that answered it computes one figure in the database. The query is re-run as the person who asked, and the answer they were given must pass it. confirmed tests had a thumbs-up on a one-question turn; incumbent tests were never rated and measure agreement, not correctness. Nothing is stored. Save the cases and run deeporg eval mine to turn them into a suite.",
				"parameters": []any{
					map[string]any{"name": "since", "in": "query", "description": "Only runs created at or after this RFC 3339 time.", "schema": map[string]any{"type": "string"}},
					map[string]any{"name": "until", "in": "query", "description": "Only runs created at or before this RFC 3339 time.", "schema": map[string]any{"type": "string"}},
					map[string]any{"name": "origin", "in": "query", "description": "Only turns of this kind.", "schema": map[string]any{"type": "string", "enum": []any{"chat", "routine", "continuation", "outcome"}}},
					map[string]any{"name": "limit", "in": "query", "description": "Runs to read (default 50, at most 200).", "schema": map[string]any{"type": "integer"}},
					map[string]any{"name": "offset", "in": "query", "description": "Runs to skip, from page.next_offset.", "schema": map[string]any{"type": "integer"}},
					map[string]any{"name": "format", "in": "query", "schema": map[string]any{"type": "string", "enum": []any{"summary"}}},
				},
				"responses": map[string]any{
					"200": jsonResponse("Mined tests, or the counts alone with ?format=summary.", map[string]any{"oneOf": []any{
						ref("AgentExperience"), ref("AgentExperienceSummary"),
					}}),
					"401": jsonResponse("Experience needs a signed-in admin.", errorBody()),
					"403": jsonResponse("The caller is not an admin.", errorBody()),
				},
			},
		},
		routeAccounts + "/{account_id}/access/requests": map[string]any{
			"x-graphjin-feature": "approvals",
			"post": map[string]any{
				"operationId": "requestAccessApproval", "tags": agentTag, "summary": "Send a reviewed permission draft to the eligible approver's Inbox",
				"parameters": []any{map[string]any{"name": "account_id", "in": "path", "required": true, "schema": text("Selected account ID as a decimal string.")}},
				"requestBody": body(objectOf(map[string]any{
					"draft":  prop("object", "Exact draft from a Permissions Agent review card."),
					"review": text("Review value returned alongside the draft."),
				}, "draft", "review")),
				"responses": map[string]any{
					"200": jsonResponse("Permission approval receipt.", objectOf(map[string]any{"id": text("Approval ID.")}, "id")),
					"400": jsonResponse("Invalid or incomplete draft.", errorBody()),
					"404": jsonResponse("Request or account unavailable.", errorBody()),
					"409": jsonResponse("Access or reviewed effects changed.", errorBody()),
					"503": jsonResponse("Approval request could not be verified.", errorBody()),
				},
			},
		},
		routeAccounts + "/{account_id}/access/requests/chat": map[string]any{
			"x-graphjin-feature": "approvals",
			"parameters": []any{
				map[string]any{"name": "account_id", "in": "path", "required": true, "schema": text("Selected account ID as a decimal string.")},
				map[string]any{"name": "thread", "in": "query", "required": true, "schema": text("Private web thread ID.")},
				map[string]any{"name": "message", "in": "query", "required": true, "schema": text("Stored assistant message ID.")},
				map[string]any{"name": "slot", "in": "query", "required": true, "schema": prop("integer", "Zero-based permission review position in the message.")},
			},
			"get": map[string]any{"operationId": "readChatAccessReview", "tags": agentTag,
				"summary": "Read a private chat access review and its current Inbox status", "responses": permissionChatResponses},
			"post": map[string]any{"operationId": "submitChatAccessReview", "tags": agentTag,
				"summary": "Save the stored access preview for approval", "requestBody": body(objectOf(map[string]any{})), "responses": permissionChatResponses},
		},
		routeAgentDocuments: map[string]any{
			"x-graphjin-feature": "documents",
			"get": map[string]any{
				"operationId": "listDocuments", "tags": agentTag, "summary": "List your documents and documents shared with you",
				"responses": map[string]any{"200": jsonResponse("Recent documents", arrayOf(ref("AgentDocumentSummary"))), "403": jsonResponse("Documents unavailable", errorBody())}},
			"post": map[string]any{
				"operationId": "manageDocument", "tags": agentTag, "summary": "Create, share, edit, refresh or capture a document",
				"description": "Use compare with a saved capture for current data or supply compare with a second report reference for a frozen comparison. Use create with a patch and optional query definitions. Use edit with the current id and revision. Use live for a fresh read or change with an exact revision for a reactive read. Supply the period and typed inputs by filter variable name. Use capture with the reviewed revision, period, inputs and digest. To save a current comparison, supply its digest and the baseline capture instead of period and inputs. Read a report with frozen and its capture id. Owners use maintenance with the current revision, purpose, refresh (manual, chat or scheduled), edits (disabled, review or direct), checkpoints (always or on_change) and protected block IDs in maintenance. Owners use replay with id, revision, capture and replay containing the proposed private edit rule, head, expected schedule version, timezone and one to eight capture ids in captures. For fixed dates use the template baseline or an earlier baseline id. For rolling use the saved window name in rolling and its recorded timezone. Set draft to true with a single capture to generate preview notes. Replay cannot apply edits or issue approvals. Use proposal with approval_id, id and revision to inspect a pending edit. Add an optional label to capture for a decision checkpoint. Owners use timeline to list recent revision and checkpoint labels. For older points pass before_revision as a revision number or before_capture as a capture id. Use history for the head, up to 100 capture ids in descending order and dated_metrics. Check has_older and has_newer. For another page pass before_capture with the oldest returned id or after_capture with the newest. Owners use revision with an exact revision to inspect the saved definition without executing it. Owners use restore with revision set to the expected head and restore_revision set to the older definition to create a new revision with live results. Owners use rolling with a current saved capture and rolling set to yesterday, last_business_day, last_week, last_month, last_quarter, last_year, last_fiscal_quarter or last_fiscal_year to save the last two completed periods. Use snapshot.window.baseline as the first capture and the returned capture as the second in compare. Use submit with an exact revision, block, request_id and values in submission. Use page with source and cursor in page. Use plan_metrics with id and the current revision to list saved metrics in the editor. Include block to look up the metrics for an existing Compare plans block. Use compare_plans with id, current revision, block and optional reserves keyed by saved metric revision. Each reserve is a decimal string. A comparison previews current data without creating an approval or committing changes. Use subscribe with Accept text/event-stream for automatic updates. Use status to check the head and current grant. Use visibility with id, revision, block and optional capture to explain who can see a section. Only owners get names. Owners use access for the recipient list, then share with sharing.version, recipient and mode (viewer, editor, or report with a capture). Live grants automatically filter sections by reader permissions. An optional nonempty sharing.sections array of block IDs and sharing.shared_title further limit a live grant. Use preview_share with the same inputs to see the current title and eligible sections without granting access. Use revoke with sharing.version and grant. Use collaborate with an id, revision and Accept text/event-stream to follow live edits. Its presence event contains the current head, a private session token and active cursors. Editors post cursor with session, revision and cursor.block plus start and end in Unicode code points or a spreadsheet cell. An empty block clears the position. Include session in live edits. Independent edits to blocks, note spans and sheet cells can rebase. Reload the revision after a conflict. Send uploads as a map of file IDs to base64 bytes with application/vnd.deeporg.document-upload+json on create or edit. Fetch file with id, revision, file and optional capture. Resolve a person with id, revision and an exact account email in person.",
				"requestBody": map[string]any{"required": true, "content": documentInput},
				"responses": map[string]any{
					"200": map[string]any{"description": "Document view, receipt, access list, status, next page, history, maintenance replay or change stream", "content": documentContent},
					"400": jsonResponse("Malformed command", errorBody()), "403": jsonResponse("Documents unavailable", errorBody()), "404": jsonResponse("Document unavailable", errorBody()), "409": jsonResponse("Revision or reviewed results changed", errorBody()), "422": jsonResponse("Invalid document or read", errorBody())}},
		},
		routeAgentMetrics: map[string]any{
			"x-graphjin-feature": "metrics",
			"get": map[string]any{
				"operationId": "listPersonalMetrics", "tags": agentTag, "summary": "List personal metrics, verified teams, suggestions, defaults and reviews",
				"responses": map[string]any{
					"200": jsonResponse("Your definitions, eligible suggestions, published defaults and reviewer queue.", objectOf(map[string]any{
						"metrics": arrayOf(ref("AgentMetric")), "writable": prop("boolean", "Whether you may save a definition."),
						"teams": arrayOf(prop("string", "Verified team name.")), "threshold": prop("integer", "Minimum independent contributors."),
						"team_defaults": arrayOf(ref("AgentMetricDefault")), "publishing_teams": arrayOf(prop("string", "Team you can publish for.")), "reviews": arrayOf(ref("AgentMetricReview")),
						"suggestions": arrayOf(ref("AgentMetricSuggestion")), "can_share": prop("boolean", "Whether you can change sharing."),
					}, "metrics", "writable", "teams", "threshold", "suggestions", "can_share", "team_defaults", "publishing_teams", "reviews")),
					"403": jsonResponse("Personal learning is unavailable.", errorBody()),
				},
			},
			"post": map[string]any{
				"operationId": "managePersonalMetric", "tags": agentTag, "summary": "Manage a personal metric, decide on a suggestion or publish a team default",
				"parameters":  []any{map[string]any{"name": "view", "in": "query", "schema": map[string]any{"type": "string", "enum": []string{"plan"}}}},
				"description": "With view=plan send PlanInspection for an owned private reply. Follow-up checks require its current snapshot. Save a bounded comparison only with remember. A changed search returns 409. Otherwise use learn with a correction. Supply message_id to correct an answer, or id to edit a specific revision. Use check or undo with the current revision id. Use share or withdraw with a revision id and team. Use preview, adopt or dismiss with a suggestion id. For team actions send team and id. Use check_default with a published revision. Send the review version for preview_review or endorse with a candidate id, publish or cancel_endorsement with a pending id, unpublish with the current id, or rollback with the previous id. A complete definition can read “Define revenue as sum amount_cents on invoices where status = paid”.",
				"requestBody": map[string]any{"required": true, "content": jsonContent(map[string]any{"oneOf": []any{ref("AgentMetricCommand"), ref("PlanInspection")}})},
				"responses": map[string]any{
					"200": jsonResponse("The saved metric, plan inspection or requested action result.", map[string]any{"oneOf": []any{ref("PlanInspectionView"), ref("AgentMetric"),
						objectOf(map[string]any{"action": prop("string", "Publication decision."), "version": prop("string", "Updated review version."), "id": prop("string", "Endorsement or revision.")}, "action", "version", "id"),
						objectOf(map[string]any{"shared": prop("boolean", "Current sharing state.")}, "shared"),
						objectOf(map[string]any{"dismissed": prop("boolean", "Suggestion dismissed.")}, "dismissed"),
						objectOf(map[string]any{"preview": prop("string", "Current value under your permissions.")}, "preview"), objectOf(map[string]any{"verdict": prop("string", "Replay result.")}, "verdict"), objectOf(map[string]any{"undone": prop("boolean", "Change undone.")}, "undone")}}),
					"400": jsonResponse("Invalid correction.", errorBody()),
					"403": jsonResponse("Action unavailable.", errorBody()),
					"404": jsonResponse("Answer unavailable.", errorBody()),
					"409": jsonResponse("Definition or suggestion changed, or the metric name is already in use.", errorBody()),
				},
			},
		},
		routeAgentFeedback: map[string]any{
			"x-graphjin-feature": "threads",
			"get": map[string]any{
				"operationId": "listAgentFeedback",
				"tags":        agentTag,
				"summary":     "Answer feedback",
				"description": "The caller's ratings of agent answers (an admin reads everyone's). Write a rating through gj_artifacts with kind feedback, target_ref the message id, content_json {rating: up|down} and content the correction. ?format=corpus returns wrong-answer reports as draft lead-corpus cases.",
				"parameters": []any{
					map[string]any{"name": "format", "in": "query", "schema": map[string]any{"type": "string", "enum": []any{"corpus"}}},
				},
				"responses": map[string]any{
					"200": jsonResponse("Reports, or corpus drafts with ?format=corpus.", map[string]any{"oneOf": []any{
						objectOf(map[string]any{"feedback": arrayOf(ref("AgentFeedbackReport"))}, "feedback"),
						objectOf(map[string]any{"cases": arrayOf(ref("AgentFeedbackCorpusCase"))}, "cases"),
					}}),
					"401": jsonResponse("Feedback needs a signed-in user.", errorBody()),
				},
			},
		},
	}
}

// agentOpenAPIRowSchemas describes the store rows the REST endpoints return as
// maps. Their property sets are checked against the row builders below.
func agentOpenAPIRowSchemas() map[string]any {
	str := func(description string) map[string]any { return prop("string", description) }
	return map[string]any{
		"AgentNotification": objectOf(map[string]any{
			"id":           str("Notification id."),
			"kind":         map[string]any{"type": "string", "description": "What happened.", "enum": []any{notificationApprovalPending, notificationRoutineAnswer, notificationRunFailed, notificationTaskVerifyFail, "task_verified", notificationAutonomousWrite, notificationOutcomeHit, notificationOutcomeMiss, refusalBudgetExceeded}},
			"severity":     map[string]any{"type": "string", "enum": []any{notificationSeverityInfo, notificationSeverityAction, notificationSeverityWarning}, "description": "action: something waits for you."},
			"title":        str("One line."),
			"body":         str("Detail, such as the change's summary or the routine's answer."),
			"ref_kind":     str("What it is about: approval, thread or task."),
			"ref_id":       str("Its id."),
			"link":         str("A console path that opens it."),
			"delegated_by": str("Who delegated the work, when an agent acted for them."),
			"seen":         prop("boolean", "Whether the owner has seen it."),
			"seen_at":      str("When it was marked seen."),
			"created_at":   str("UTC, fixed width: text order is time order."),
		}, "id", "kind", "title", "seen", "created_at"),
		"AgentDeltaEvent": objectOf(map[string]any{
			"text":  str("The reply text so far."),
			"reset": prop("boolean", "The text restarted (the model began a new draft); replace what was shown."),
		}, "text", "reset"),
		"AgentApprovalRecord": objectOf(map[string]any{
			"id":               str("Approval id."),
			"thread_id":        str("The thread of the turn that proposed it, if any."),
			"run_id":           str("The run that proposed it, if any."),
			"query":            str("The reviewed mutation or goal query."),
			"variables":        map[string]any{"description": "Its variables."},
			"namespace":        str("The namespace it runs in."),
			"summary":          map[string]any{"description": "What it changes: target, operation and values."},
			"decision_history": map[string]any{"description": "Authorized scenario comparison, owner decision, commit receipt, monitored readings and linked recovery approval when available."},
			"preview":          map[string]any{"description": "Rows from a rolled back dry run, ordered goal steps or the reason a preview is unavailable."},
			"hash":             str("Binds a decision to this exact write."),
			"status":           map[string]any{"type": "string", "enum": []any{approvalStatusPending, approvalStatusApproved, approvalStatusExecuted, approvalStatusFailed, approvalStatusRejected, approvalStatusExpired}},
			"result":           map[string]any{"description": "An approved goal exposes resumeAfter in RFC 3339 format. A settled goal reports confirmed steps and verification. Other writes return their execution result."},
			"error":            str("Why an approved write failed."),
			"created_at":       str("RFC 3339."),
			"expires_at":       str("RFC 3339; a pending approval reads as expired after it."),
			"decided_at":       str("RFC 3339."),
			"owner_id":         str("Who asked; only they can decide it."),
			"origin":           map[string]any{"type": "string", "enum": []any{"", approvalOriginChat, approvalOriginRoutine, approvalOriginContinuation}, "description": "What proposed it: a chat turn, a watch routine, or a continuation after an earlier decision."},
			"watch_id":         str("The watch whose routine proposed it."),
			"event_id":         str("The watch event that routine ran for."),
			"profile":          str("The bot the run used, if any."),
			"decided_by":       str("Who or what decided it: the owner, or autonomy:<rule> when a configured rule let it run."),
			"delegated_by":     str("Whom a service-identity run acted for."),
			"expect":           map[string]any{"description": "What the change should achieve, checked after it runs: {query, path, op, value, within_hours, baseline, text}. null when none was given."},
			"outcome":          map[string]any{"description": "The outcome check once the change ran: {status: pending|checking|hit|miss|error, value, due_at, checked_at}. null before."},
		}, "id", "hash", "status", "query"),
		"AgentReliabilityTally": objectOf(map[string]any{
			"key":      str("What is tallied: all, a watch id, an agent_profile id, or a change such as data.update support_tickets."),
			"checked":  prop("integer", "Changes checked."),
			"hits":     prop("integer", "Changes that did what they were expected to."),
			"misses":   prop("integer", "Changes that did not."),
			"hit_rate": map[string]any{"type": []any{"number", "null"}, "description": "hits / checked."},
		}, "key", "checked", "hits", "misses"),
		"AgentThread": objectOf(map[string]any{
			"id":              str("Thread id."),
			"title":           str("Title."),
			"profile":         str("The bot (agent_profile id) the thread talks to, if any."),
			"status":          str("Thread status."),
			"channel":         str("Where the thread lives."),
			"active_run_id":   str("The running turn, if any."),
			"last_message_at": str("RFC 3339."),
			"last_seen_at":    str("RFC 3339."),
			"unread":          prop("boolean", "An answer arrived after the owner last looked."),
			"is_home":         prop("boolean", "This is the owner's permanent primary-agent conversation."),
			"created_at":      str("RFC 3339."),
			"updated_at":      str("RFC 3339."),
			"owner_ref":       str("An opaque reference to the owner."),
		}, "id"),
		"AgentRun": objectOf(map[string]any{
			"id":           str("Run id."),
			"thread_id":    str("Its thread."),
			"status":       map[string]any{"type": "string", "enum": []any{runStatusRunning, runStatusCancelRequested, runStatusDone, runStatusCancelled, runStatusFailed}},
			"tokens_in":    prop("integer", "Model input tokens."),
			"tokens_out":   prop("integer", "Model output tokens."),
			"total_tokens": prop("integer", "Sum of model input and output tokens."),
			"llm_calls":    prop("integer", "Model calls."),
			"error":        str("Why it failed."),
			"created_at":   str("RFC 3339."),
			"updated_at":   str("RFC 3339."),
			"finished_at":  str("RFC 3339."),
		}, "id", "status"),
		"AgentFeedbackReport": objectOf(map[string]any{
			"id":            str("Feedback artifact id."),
			"message_id":    str("The rated answer."),
			"thread_id":     str("Its thread."),
			"run_id":        str("Its run."),
			"question":      str("The question it answered, from the thread."),
			"answer":        str("The answer as stored."),
			"answer_status": str("The answer's reply status."),
			"trace_id":      str("The run's trace id."),
			"history":       arrayOf(objectOf(map[string]any{"role": str("user or assistant"), "content": str("The turn.")})),
			"queries":       arrayOf(str("A query the data agent ran for this answer, in order.")),
			"rating":        map[string]any{"type": "string", "enum": []any{feedbackRatingUp, feedbackRatingDown}},
			"correction":    str("What the answer should have said, in the person's words."),
			"updated_at":    str("RFC 3339."),
		}, "id", "message_id", "rating"),
		"AgentFeedbackCorpusCase": objectOf(map[string]any{
			"id":       str("Draft case id."),
			"group":    str("Always field."),
			"prompt":   str("The question."),
			"turns":    arrayOf(str("An earlier user turn to replay.")),
			"draft":    prop("boolean", "Always true: a draft has no oracle yet."),
			"observed": objectOf(map[string]any{"answer": str("What the agent said."), "status": str("Its reply status."), "trace_id": str("Its trace."), "queries": arrayOf(str("A query the data agent ran, in order: where an oracle starts."))}),
			"expected": str("The person's correction."),
			"todo":     str("What to add before the case joins the corpus."),
		}, "id", "prompt", "draft"),
	}
}

// The hand-written row schemas must name exactly the keys the row builders
// return, or the spec would document fields the server never sends.
func TestAgentOpenAPIRowSchemasMatchTheRows(t *testing.T) {
	schemas := agentOpenAPIRowSchemas()
	for name, row := range map[string]map[string]any{
		"AgentApprovalRecord": approvalAPIRow(map[string]any{}, time.Now()),
		"AgentThread":         threadAPIRow(map[string]any{}),
		"AgentRun":            runAPIRow(map[string]any{}),
		"AgentNotification":   notificationAPIRow(map[string]any{}),
	} {
		if got, want := schemaKeys(schemas[name]), mapKeys(row); !reflect.DeepEqual(got, want) {
			t.Errorf("%s properties = %v, row keys = %v", name, got, want)
		}
	}

	svc, threadID := newFeedbackService(t)
	ctx := approvalUserCtx("user_1")
	if _, err := rateAnswer(svc, ctx, threadID+"-00000004", "down", "It is $1,850."); err != nil {
		t.Fatal(err)
	}
	reports := mustFeedback(t, svc, ctx)
	if got, want := schemaKeys(schemas["AgentFeedbackReport"]), mapKeys(reports[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("AgentFeedbackReport properties = %v, report keys = %v", got, want)
	}
	drafts := feedbackCorpusDrafts(reports)
	if got, want := schemaKeys(schemas["AgentFeedbackCorpusCase"]), mapKeys(drafts[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("AgentFeedbackCorpusCase properties = %v, draft keys = %v", got, want)
	}
}

// Every agent route the server registers is described.
func TestAgentOpenAPICoversEveryAgentRoute(t *testing.T) {
	var doc struct {
		Paths map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(agentOpenAPISpec, &doc); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{routeAgent, routeAgentStatus, routeConversations, routeGuide, routeLegacyContext, routeDefinitions, routeOperating, setupOperating, routeAgentRuns, routeAgentProfiles, routeAgentApprovals, routeAgentFeedback, routeAgentMetrics, routeAgentDocuments, routeAgentExperience, routeNotifications, routeAgentReliability} {
		found := false
		for path := range doc.Paths {
			if path == route || strings.HasPrefix(path, strings.TrimSuffix(route, "/")+"/") {
				found = true
			}
		}
		if !found {
			t.Errorf("route %s has no path in %s", route, agentOpenAPIFile)
		}
	}
}

func schemaKeys(schema any) []string {
	return mapKeys(mapFromAny(mapFromAny(schema)["properties"]))
}

func mapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Real serialized values must validate against the schemas the spec serves:
// a field the server sends but the spec does not describe fails here.
func TestAgentOpenAPISchemasAcceptWhatTheServerSends(t *testing.T) {
	rest := []byte(`{"openapi":"3.0.0","info":{"title":"GraphJin REST API","version":"1.0.0"},"paths":{"/top_accounts":{"get":{"responses":{"200":{"description":"ok"}}}}},"components":{"schemas":{"accounts":{"type":"object"}}}}`)
	all := map[string]bool{"status": true, "agent": true, "threads": true, "profiles": true, "approvals": true, "notifications": true}
	merged, err := withAgentOpenAPI(rest, all)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := schemavalidator.UnmarshalJSON(bytes.NewReader(merged))
	if err != nil {
		t.Fatal(err)
	}
	c := schemavalidator.NewCompiler()
	if err := c.AddResource("spec.json", doc); err != nil {
		t.Fatal(err)
	}
	validate := func(schema string, value any) {
		t.Helper()
		s, err := c.Compile("spec.json#/components/schemas/" + schema)
		if err != nil {
			t.Fatalf("compile %s: %v", schema, err)
		}
		raw, _ := json.Marshal(value)
		inst, err := schemavalidator.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(inst); err != nil {
			t.Errorf("%s rejects %s: %v", schema, raw, err)
		}
	}

	resp := gjagent.Response{
		Status: gjagent.StatusNeedsApproval, Answer: "This change needs your approval.",
		Figures:  []gjagent.Figure{{Text: "$300.00", Source: gjagent.FigureSourceDataAgent}, {Text: "12"}},
		Data:     map[string]any{"invoices": []any{map[string]any{"amount_cents": 30000}}},
		Approval: &gjagent.Approval{ID: "apr_1", Hash: "h", Summary: "update 1 row", Query: "mutation { x }", Variables: map[string]any{"id": 1}, ExpiresAt: "2026-11-10T00:00:00Z"},
		Display: []gjagent.DisplayHint{{Root: "invoices", Kind: "line", Question: "q", RowCount: 1, Rows: []any{map[string]any{"due_at": "2026-11-04"}},
			Columns: []gjagent.DisplayColumn{{Name: "due_at", Type: "text", Role: "time"}, {Name: "sum_amount_cents", Role: "measure", Aggregate: "sum"}}}},
		Notices:  []gjagent.ResponseNotice{{Kind: "unverified_figures", Message: "m", Count: 1, WatchIDs: []string{"w"}}},
		Errors:   []gjagent.ErrorInfo{{Message: "e", Extensions: map[string]any{"code": "x"}}},
		Refusal:  &gjagent.Refusal{Code: "c", Because: []string{"b"}, Unblock: []gjagent.UnblockStep{{}}, PolicyFinal: true},
		Usage:    map[string]any{"tokens": 1},
		TraceID:  "agent-1",
		Skills:   []gjagent.SkillUsage{{}},
		Memories: []gjagent.MemoryUsage{{}},
	}
	validate("AgentResponse", resp)
	validate("AgentThreadResponse", threadAgentResponse{Response: resp, ThreadID: "th_1", RunID: "run_1"})
	validate("AgentRequest", map[string]any{"instruction": "hi", "thread_id": "th_1", "history": []any{map[string]any{"role": "user", "content": "x"}}, "max_steps": 4, "return_trace": true})
	validate("AgentStatus", agentStatusResponse{Status: "ready", AcceptsHistory: true, Selection: &gjagent.SelectionConfig{}})
	validate("AgentActionEvent", gjagent.ActionEvent{Index: 1, Tool: "execute_graphql", Args: map[string]any{"query": "{}"}, Status: "ok", Delegate: 1})
	// Store rows hold strings: every approval column is NOT NULL DEFAULT ''.
	approvalRow := map[string]any{"variables_json": `{"id":1}`, "summary_json": `{"table":"t"}`, "preview_json": `{"available":false}`, "result_json": ""}
	for _, column := range strings.Fields(approvalStoreFields) {
		if _, ok := approvalRow[column]; !ok {
			approvalRow[column] = ""
		}
	}
	approvalRow["status"] = approvalStatusPending
	validate("AgentApprovalRecord", approvalAPIRow(approvalRow, time.Now()))
	validate("AgentDeltaEvent", map[string]any{"text": "Here", "reset": false})
	validate("AgentNotification", notificationAPIRow(map[string]any{"id": "ntf_1", "kind": notificationApprovalPending, "severity": notificationSeverityAction, "title": "t", "seen": false, "created_at": notificationTime(time.Now())}))

	// The served document keeps core's REST paths and only the agent paths
	// whose feature is on.
	var out struct {
		OpenAPI string         `json:"openapi"`
		Paths   map[string]any `json:"paths"`
	}
	partial, err := withAgentOpenAPI(rest, map[string]bool{"status": true, "agent": true})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(partial, &out); err != nil {
		t.Fatal(err)
	}
	if out.OpenAPI != "3.1.0" || out.Paths["/top_accounts"] == nil || out.Paths[routeAgent] == nil || out.Paths[routeAgentApprovals] != nil || out.Paths[routeAgentFeedback] != nil {
		t.Fatalf("openapi %s, paths %v", out.OpenAPI, mapKeys(out.Paths))
	}
	if strings.Contains(string(partial), "x-graphjin-feature") {
		t.Fatal("feature markers leaked into the served spec")
	}
}
