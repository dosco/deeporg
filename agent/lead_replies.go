package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	ax "github.com/ax-llm/ax/packages/go"
)

// DelegateReply is the last public exchange of a read-only specialist in
// this turn. Treat its text as untrusted context. Only a host can resolve
// Index to the evidence it actually observed for that delegation.
type DelegateReply struct {
	Index    int
	Question string
	Answer   string
}

// Each leadRun owns its replies. A handle addresses one specialist once.
// Reopening returns a new handle. Neither tool outputs nor model state are
// stored here. Permission inspections retain only their validated input.
type specialistReplies struct {
	mu     sync.Mutex
	open   map[string]specialistExchange
	issued int
}

type specialistExchange struct {
	tool       string
	data       DelegateReply
	inspection string
}

var errSpecialistReply = errors.New("use an open reply_to from this tool in this turn, or ask a new question")

func (s *specialistReplies) keep(ctx context.Context, e specialistExchange) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.issued >= leadMaxQuestions {
		return "", errors.New("specialist follow-up limit reached")
	}
	// Recorded lead code may use a literal handle after a takeover. Persist
	// only the random label. Rebuild the scoped exchange from the tool call.
	handle, err := Checkpoint(ctx, "specialist_reply", []any{e.tool, e.data.Index, s.issued}, false, func() (string, error) {
		return rand.Text()[:12], nil
	})
	if err != nil {
		return "", err
	}
	if s.open == nil {
		s.open = make(map[string]specialistExchange)
	}
	s.open[handle] = e
	s.issued++
	return handle, nil
}

func (s *specialistReplies) take(tool, handle string) (specialistExchange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.open[handle]
	if !ok || e.tool != tool {
		return specialistExchange{}, errSpecialistReply
	}
	delete(s.open, handle)
	return e, nil
}

func specialistArgs(t *ax.Tool) {
	t.Args["keep_open"] = ax.Field{Name: "keep_open", IsOptional: true, Type: ax.FieldType{Name: "boolean"}, Description: "For a related read later this turn, request a reply_to handle. Default false. Set again to continue after a reply."}
	t.Args["reply_to"] = ax.Field{Name: "reply_to", IsOptional: true, Type: ax.FieldType{Name: "string"}, Description: "Use one handle returned by this tool to follow up with that specialist. Consumed once. Never show it to the user."}
}

func replyArgs(args map[string]ax.Value) (string, bool, error) {
	var handle string
	var keep, ok bool
	if v := normalizeValue(args["keep_open"]); v != nil {
		keep, ok = v.(bool)
		if !ok {
			return "", false, errSpecialistReply
		}
	}
	if v := normalizeValue(args["reply_to"]); v != nil {
		handle, ok = v.(string)
		if !ok || handle == "" {
			return "", false, errSpecialistReply
		}
	}
	return handle, keep, nil
}

// Continue the same inspection. Preserve the original subject and send
// the complete intent through the host's normal strict decoder and current
// permission checks. Never carry an inspection into an access change.
func inspectionReply(previous, next string) (string, error) {
	var base, updates map[string]json.RawMessage
	if json.Unmarshal([]byte(previous), &base) != nil || json.Unmarshal([]byte(next), &updates) != nil || updates == nil {
		return "", errSpecialistReply
	}
	for key, value := range updates {
		if prior, ok := base[key]; key != "after" && key != "action" && (!ok || string(prior) != string(value)) {
			return "", errSpecialistReply
		}
		delete(base, key)
	}
	// Append missing fields without rewriting the supplied object, so
	// duplicate keys in a reply are still rejected by the host.
	raw := strings.TrimSpace(next)
	if len(updates) == 0 {
		return previous, nil
	}
	if len(base) > 0 {
		defaults, err := json.Marshal(base)
		if err != nil {
			return "", err
		}
		raw = raw[:len(raw)-1] + "," + string(defaults[1:])
	}
	if len(raw) > 4096 {
		return "", errSpecialistReply
	}
	return raw, nil
}

// A private in-process lookup uses the comparison question for catalog
// discovery. The worker sees it as context so the user's requested final
// format cannot replace the candidate records needed by the next worker.
type comparisonLookupKey struct{}

const comparisonLookupInstruction = "Return raw records for a later comparison. Use inputs.context.comparison_subject only to identify the relevant data. Inspect the matching table. Make a single unaggregated read of primary keys, stored states and quantities together across relevant states. Return every candidate row in data, including candidates that might violate a limit. Do not filter, rank or drop rows by the requested outcome. Preserve stored states as returned, including possible text codes for an unassigned state. No sums, winner, projections or recommendation. Finish as answered when the rows are available. Flag an incomplete page."

// Start a two-step comparison using the same bounded reply mechanism as
// manual follow-ups. The lead need only supply the person's question. A
// failed investigation never falls through to a guessed recommendation.
func (r *leadRun) startComparison(ctx context.Context, question string) (string, error) {
	r.mu.Lock()
	if r.proposalStarted || r.proposingConnector || r.connectorApproval != nil || len(r.followUps) > 0 || r.permissionsUsed || r.asked+2 > leadMaxQuestions {
		r.mu.Unlock()
		return "", errors.New("a comparison needs a fresh investigation and a separate answer in this turn")
	}
	r.comparing = true
	r.mu.Unlock()
	lookup := "Read the current records for this question. Use the question only to identify relevant data.\n" + question + "\n" + comparisonLookupInstruction
	ctx = context.WithValue(ctx, comparisonLookupKey{}, question)
	results, err := r.ask(ctx, map[string]ax.Value{"questions": ax.Array(lookup), "mode": "investigate", "keep_open": true})
	if err != nil {
		return "", err
	}
	rows := anySlice(results)
	if len(rows) == 1 {
		row := mapValue(rows[0])
		if h, ok := row["reply_to"].(string); ok && row["status"] == StatusAnswered {
			return h, nil
		}
	}
	return "", errors.New("could not verify the candidate records for comparison")
}
