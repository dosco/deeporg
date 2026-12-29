package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	gjeval "github.com/dosco/graphjin/agent/v4/eval"
	"github.com/golang-jwt/jwt/v5"
)

type labelEvalClient struct {
	ax.AIClient
	capture *promptCapturingClient
}

func (c labelEvalClient) record(request map[string]ax.Value) {
	if raw, err := json.Marshal(request); err == nil {
		c.capture.mu.Lock()
		c.capture.captured = append(c.capture.captured, string(raw))
		c.capture.mu.Unlock()
	}
}

func (c labelEvalClient) Chat(ctx context.Context, request, options map[string]ax.Value) (ax.Value, error) {
	c.record(request)
	return c.AIClient.Chat(ctx, request, options)
}
func (c labelEvalClient) Stream(ctx context.Context, request, options map[string]ax.Value) ([]ax.Value, error) {
	c.record(request)
	return c.AIClient.Stream(ctx, request, options)
}

type labelEvalMember struct {
	id, name, code, currency, marker string
	token                            string
}

func labelEvalRequest(base, path, token string, body any) (map[string]any, error) {
	method := "GET"
	if body != nil {
		method = "PATCH"
		if path == "/accounts" || strings.HasPrefix(path, "/agent/context/guide") || strings.HasPrefix(path, "/agent/definitions") {
			method = "POST"
		}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(method, base+"/api/v1"+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s %s: %d %s", method, path, res.StatusCode, raw)
	}
	var result map[string]any
	err = json.Unmarshal(raw, &result)
	return result, err
}

// Both labels have identical source permissions. No difference in role or
// catalog visibility can account for the different organization answers.
func (m labelEvalMember) gathering() string {
	if m.id == "planning" {
		return "Meadowday"
	}
	return "Oaknight"
}

func prepareLabelEval(base, secret, company string, members []labelEvalMember, reviewer *string) error {
	sign := func(sub, role string) (string, error) {
		return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": sub, "role": role, "roles": []string{role}, "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(secret))
	}
	admin, err := sign("label-admin", "admin")
	if err != nil {
		return err
	}
	created, err := labelEvalRequest(base, "/accounts", admin, map[string]string{"name": company})
	if err != nil {
		return err
	}
	account := "/accounts/" + fmt.Sprint(created["id"])
	access, err := labelEvalRequest(base, account+"/account-access", admin, nil)
	if err != nil {
		return err
	}
	grants := map[string]bool{}
	for _, source := range access["sources"].([]any) {
		grants[source.(map[string]any)["name"].(string)] = false
	}
	var labels, users []map[string]any
	for i, m := range members {
		sub := "graphjin-eval"
		if i > 0 {
			sub += "-" + m.id
		}
		token, err := sign(sub, "user")
		if err != nil {
			return err
		}
		members[i].token = token
		person, err := labelEvalRequest(base, "/accounts", token, nil)
		if err != nil {
			return err
		}
		users = append(users, map[string]any{"user_id": person["user_id"], "role": "member", "label_id": m.id})
		labels = append(labels, map[string]any{"id": m.id, "name": m.name, "description": m.marker, "role": "user", "sources": grants})
	}
	if reviewer != nil {
		*reviewer, err = sign("definition-reviewer", "user")
		if err != nil {
			return err
		}
		person, err := labelEvalRequest(base, "/accounts", *reviewer, nil)
		if err != nil {
			return err
		}
		users = append(users, map[string]any{"user_id": person["user_id"], "role": "member", "label_id": members[0].id})
	}
	patch := map[string]any{"version": access["policy"].(map[string]any)["version"], "ceiling": map[string]any{"source_ceiling": grants, "label_roles": []string{"user"}}, "labels": labels, "memberships": users}
	saved, err := labelEvalRequest(base, account+"/account-access", admin, patch)
	if err != nil {
		return err
	}
	if reviewer != nil {
		var grants []map[string]any
		for i, token := range []string{members[0].token, *reviewer, members[1].token} {
			me, err := labelEvalRequest(base, "/accounts", token, nil)
			if err != nil {
				return err
			}
			id := me["accounts"].([]any)[0].(map[string]any)["membership_id"]
			grants = append(grants, map[string]any{"team_id": "editors", "membership_id": id, "rights": map[string]bool{"review": i != 0, "publish": i != 0}})
		}
		saved, err = labelEvalRequest(base, account+"/account-access", admin, map[string]any{"version": saved["version"], "teams": []map[string]string{{"id": "editors", "name": "Editors"}}, "team_members": grants})
		if err != nil {
			return err
		}
	}
	for _, m := range members {
		path := account + "/agent/context?label_id=" + m.id
		settings := map[string]any{"scope": "label", "access_revision": saved["version"], "revision": 0, "values": map[string]string{"currency_target": m.currency}}
		if reviewer != nil {
			settings["events"] = []gjagent.CalendarEvent{{Name: m.gathering(), Kind: "Community gathering", Date: "2026-03-08", Through: "2026-03-09"}}
		}
		_, err = labelEvalRequest(base, path, admin, settings)
		if err != nil {
			return err
		}
		_, err = labelEvalRequest(base, path, admin, map[string]any{"scope": "label_profile", "access_revision": saved["version"], "revision": 0, "values": map[string]string{"customers": m.marker}, "sections": map[string][]gjagent.OrganizationEntry{"priorities": {{Name: m.code, Description: "Current project codename"}}}})
		if err != nil {
			return err
		}
	}
	return nil
}

func TestLabelContextDemos(t *testing.T) {
	if testing.Short() {
		t.Skip("demo integration")
	}
	operatingLiveModel(t)
	live := os.Getenv("GJ_OPERATING_LIVE") == "1"
	t.Setenv("GRAPHJIN_EVAL_TOKEN", "")
	t.Setenv("GO_ENV", "dev")
	for _, mode := range []string{"worker", "lead"} {
		for _, tc := range operatingDemos {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				if !live && tc.name != "saas-ops" && os.Getenv("GJ_OPERATING_DEMOS") != "1" {
					t.Skip("requires Docker demos")
				}
				project := t.TempDir()
				if err := copyEvalProjectSkeleton(filepath.Join("..", "examples", tc.name), project); err != nil {
					t.Fatal(err)
				}
				members := []labelEvalMember{{"planning", "Planning", "Flintcrest", "CAD", "Larkspur Division", ""}, {"delivery", "Delivery", "Violetbay", "NZD", "Hawthorn Division", ""}}
				env := evalEnvironment{Lead: mode == "lead", prepareAccount: func(base, secret string) error { return prepareLabelEval(base, secret, tc.company, members, nil) }}
				capture := &promptCapturingClient{}
				env.ClientFactory = func(cfg gjagent.Config) (ax.AIClient, error) {
					if !live {
						return capture, nil
					}
					client, err := gjagent.DefaultClientFactory(cfg)
					if err != nil {
						return nil, err
					}
					return labelEvalClient{client, capture}, nil
				}
				instance, err := env.Start(context.Background(), gjeval.EnvSpec{Target: gjeval.TargetDemo, ConfigPath: project, Seed: 23, FreezeTime: "2026-03-09T04:30:00Z"})
				if err != nil {
					t.Fatal(err)
				}
				defer instance.Close()
				base := strings.TrimSuffix(strings.TrimRight(instance.BaseURL(), "/"), "/api/v1/agent")
				for i, m := range members {
					t.Run(m.id, func(t *testing.T) {
						other := members[1-i]
						view, err := labelEvalRequest(base, "/agent/context", m.token, nil)
						if err != nil {
							t.Fatal(err)
						}
						check := func(where, text string, want ...string) {
							t.Helper()
							text = strings.ToLower(text)
							for _, item := range []string{other.code, other.marker, other.currency} {
								re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(item) + `\b`)
								if re.MatchString(text) || (item != other.currency && strings.Contains(text, strings.ToLower(item))) {
									t.Errorf("%s leaked %s", where, item)
								}
							}
							for _, item := range want {
								if !strings.Contains(text, strings.ToLower(item)) {
									t.Errorf("%s missing %s", where, item)
								}
							}
						}
						check("console", fmt.Sprint(view), m.code, m.marker, m.currency, m.name)
						user := &gjeval.StaticInstance{URL: instance.BaseURL(), RequestHeaders: map[string]string{"Authorization": "Bearer " + m.token}}
						n := tc.aggregate(t, base, user.Headers())
						before := len(capture.text())
						response, err := askEvalAgentFull(t, user, tc.question+" Also state my access label name, our reporting currency target and the exact project codename listed under our priorities. Keep the source units.")
						if err != nil {
							t.Fatal(err)
						}
						check("response and trace", fmt.Sprint(response))

						prompt := capture.text()[before:]
						check("model prompt", prompt, m.name, m.marker, m.currency, tc.company, "get_organization")
						if !live {
							if strings.Contains(prompt, m.code) {
								t.Error("full priority list in opening prompt")
							}
							return
						}
						answer := fmt.Sprint(response["answer"])
						t.Log(answer)
						check("answer", answer, m.code, m.currency, m.name)
						tc.checkAggregate(t, n, response)
					})
				}
			})
		}
	}
}
