package serv

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v3"
)

func backgroundOwner(user, account, role string) ReviewDelegation {
	return ReviewDelegation{UserID: user, AccountID: account, Role: role}
}

func mustReview(t *testing.T, s *graphjinService, id string) *humanReview {
	t.Helper()
	q, err := s.loadReview(context.Background(), id)
	if err != nil || q == nil {
		t.Fatalf("load %q: %v", id, err)
	}
	return q
}

func allowBackground(t *testing.T, s *graphjinService, ctx context.Context, row map[string]any, as string) *humanReview {
	t.Helper()
	detail := mapFromAny(row["detail"])
	if detail["background_as"] != as || stringMapValue(detail, "background_offer") == "" {
		t.Fatalf("no %s offer: %+v", as, row)
	}
	id := stringMapValue(row, "id")
	input := map[string]any{"action": "delegate", "expected_version": row["version"], "target": detail["background_offer"]}
	out := reviewGraph(t, s, ctx, reviewChangeQuery, map[string]any{"id": id, "input": input})
	q := mustReview(t, s, id)
	if q.Delegation == nil || q.Status != reviewWaiting || !strings.Contains(out, "background_enabled") {
		t.Fatalf("grant failed: %s", out)
	}
	return q
}

func answerForBackground(t *testing.T, s *graphjinService, q *humanReview) *humanReview {
	t.Helper()
	ctx := metricMember("expert", q.Account, "Finance leads")
	if out := reviewGraph(t, s, ctx, reviewListQuery, nil); !strings.Contains(out, q.ID) || strings.Contains(out, "background_") || strings.Contains(out, q.Delegation.Pin) {
		t.Fatalf("unexpected incoming view %s", out)
	}
	if _, err := s.reviewDecision(ctx, q.Namespace, reviewCommand{ID: q.ID, Action: "answer", Version: q.Version, Value: q.Options[1]}); err != nil {
		t.Fatal(err)
	}
	q = mustReview(t, s, q.ID)
	if q.Status != reviewQueued {
		t.Fatalf("state %s", q.Status)
	}
	return q
}

func queuedReview(t *testing.T) (*graphjinService, context.Context, *scriptedAgentRunner, *humanReview) {
	t.Helper()
	s, ctx, r, task := workFixture(t)
	s.conf().ReviewDelegations = []ReviewDelegation{backgroundOwner("owner", "org", "user")}
	th, p := workThread(t, s, ctx, task, workPrompt)
	row, err := s.reviewDecision(ctx, "", workSend(p.ID, th))
	if err != nil {
		t.Fatal(err)
	}
	q := answerForBackground(t, s, allowBackground(t, s, ctx, row, "owner"))
	r.req = gjagent.Request{}
	r.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Fresh report"}
	return s, ctx, r, q
}

func TestReviewBackgroundBusyAndCompetingWorkers(t *testing.T) {
	s, ctx, r, q := queuedReview(t)
	if err := s.claimThreadRun(ctx, q.Thread, "busy"); err != nil {
		t.Fatal(err)
	}
	if err := s.continueQueuedReviews(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	q = mustReview(t, s, q.ID)
	if q.Attempt != 0 || q.Status != reviewQueued || q.RetryAt.IsZero() || r.req.Instruction != "" {
		t.Fatal("lost the busy request")
	}
	if err := s.releaseThreadRun(ctx, q.Thread, "busy"); err != nil {
		t.Fatal(err)
	}
	q.RetryAt = time.Time{}
	if err := s.saveReview(ctx, q); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			done <- s.continueQueuedReviews(metricMember("reviewer", "other", "Finance leads"), time.Now())
		}()
	}
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	q = mustReview(t, s, q.ID)
	if q.Status != reviewDone || q.Attempt != 1 || !r.conf.ReadOnly || !q.owned(r.ctx) || reviewGroup(r.ctx, "private") || reviewGroup(r.ctx, "Finance leads") || r.req.TaskID != q.TaskID {
		t.Fatalf("wrong continuation: %+v", q)
	}
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: q.ID, Action: "continue", Version: q.Version}); err == nil {
		t.Fatal("continued a second time")
	}
	messages, err := s.threadMessages(ctx, q.Thread)
	if err != nil || len(messages) != 4 {
		t.Fatalf("expected exactly one new turn: %d %v", len(messages), err)
	}
}

func TestReviewBackgroundRevalidation(t *testing.T) {
	for _, tc := range []string{"revoked", "disabled", "role", "account", "requester group", "expired", "owner revoke", "stale task", "namespace"} {
		t.Run(tc, func(t *testing.T) {
			s, ctx, r, q := queuedReview(t)
			now := time.Now()
			switch tc {
			case "revoked":
				s.conf().ReviewDelegations = nil
			case "role":
				s.conf().ReviewDelegations[0].Role = "limited"
			case "account":
				s.conf().ReviewDelegations[0].AccountID = "different"
			case "namespace":
				s.conf().ReviewDelegations[0].Namespace = "different"
			case "disabled":
				s.conf().Agent.ReadOnly = true
			case "requester group":
				s.conf().ReviewRoutes[0].RequesterGroup = "private"
			case "expired":
				now = q.Expires
			case "stale task":
				q.WorkPin = "outdated"
				if err := s.saveReview(ctx, q); err != nil {
					t.Fatal(err)
				}
			case "owner revoke":
				cmd := reviewCommand{ID: q.ID, Action: "revoke", Version: q.Version}
				if _, err := s.reviewDecision(metricMember("expert", "org", "Finance leads"), "", cmd); err == nil {
					t.Fatal("reviewer revoked owner consent")
				}
				if _, err := s.reviewDecision(ctx, "", cmd); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.continueQueuedReviews(context.Background(), now); err != nil {
				t.Fatal(err)
			}
			cur := mustReview(t, s, q.ID)
			if cur.Status != reviewReady || cur.Attempt != 0 || !cur.ManualOnly || cur.Delegation != nil || cur.Answer != q.Answer || r.req.Instruction != "" {
				t.Fatalf("unexpected execution: %+v", cur)
			}
			if tc == "revoked" || tc == "owner revoke" {
				if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: q.ID, Version: cur.Version, Action: "continue"}); err != nil {
					t.Fatal(err)
				}
				if !q.owned(r.ctx) || !r.conf.ReadOnly || mustReview(t, s, q.ID).Status != reviewDone {
					t.Fatal("manual fallback failed")
				}
				checkWorkTrail(t, s, ctx, q.TaskID, 4)
			}
		})
	}
}

func TestReviewDelegationConsent(t *testing.T) {
	s, ctx, _, task := workFixture(t)
	th, p := workThread(t, s, ctx, task, workPrompt)
	row, err := s.reviewDecision(ctx, "", workSend(p.ID, th))
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(row["actions"].([]string), "delegate") {
		t.Fatal("session role alone was accepted")
	}
	s.conf().ReviewDelegations = []ReviewDelegation{backgroundOwner("owner", "org", "user")}
	q := mustReview(t, s, p.ID)
	cmd := reviewCommand{ID: p.ID, Action: "delegate", Version: q.Version, Target: "service"}
	if _, err := s.reviewDecision(ctx, "", cmd); !errors.Is(err, errReviewStale) {
		t.Fatal("accepted client identity", err)
	}
	offer := s.reviewView(ctx, *q, time.Now())
	cmd.Target = stringMapValue(mapFromAny(offer["detail"]), "background_offer")
	for _, foreign := range []context.Context{metricMember("owner", "other"), metricMember("expert", "org", "Finance leads"), withAgentCaller(ctx)} {
		if _, err := s.reviewDecision(foreign, "", cmd); err == nil {
			t.Fatal("not the requester")
		}
	}
	q = allowBackground(t, s, ctx, offer, "owner")
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "redirect", Route: "Other"}); err != nil {
		t.Fatal(err)
	}
	q = mustReview(t, s, p.ID)
	if q.Delegation != nil || slices.Contains(s.reviewActions(ctx, *q, time.Now()), "delegate") {
		t.Fatal("carried over consent or inferred a group")
	}
}

func TestReviewBackgroundLocalAccount(t *testing.T) {
	for _, scenario := range []string{"disabled", "password reset", "replaced in the same second", "pre-upgrade consent"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, r, _ := workFixture(t)
			s.accounts = newAccountsTestService(t).accounts
			acct, err := s.accounts.create(context.Background(), "owner@example.org", "test-password-long", "user")
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(metricMember(acct.ID, ""), localAccountKey{}, acct.ID)
			ctx = context.WithValue(ctx, localAccountInstanceKey{}, acct.InstanceID)
			th, p := workThread(t, s, ctx, workTask(t, s, ctx), workPrompt)
			row, err := s.reviewDecision(ctx, "", workSend(p.ID, th))
			if err != nil {
				t.Fatal(err)
			}
			q := answerForBackground(t, s, allowBackground(t, s, ctx, row, "owner"))
			if s.checkedReviewAuthority(*q) == nil {
				t.Fatal("the current account's consent could not be used")
			}
			switch scenario {
			case "disabled", "password reset":
				if _, err := s.accounts.change(ctx, acct.Email, func(a *localAccount) error {
					if scenario == "disabled" {
						a.Disabled = true
					} else {
						a.SessionsAfter = time.Now().Unix()
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			case "replaced in the same second":
				if _, err := s.accounts.store.del(ctx, accountKind, acct.ID); err != nil {
					t.Fatal(err)
				}
				if s.checkedReviewAuthority(*q) != nil {
					t.Fatal("removed account still authorized the review")
				}
				replacement, err := s.accounts.create(ctx, acct.Email, "other-test-password", "user")
				if err != nil {
					t.Fatal(err)
				}
				replacement.CreatedAt = acct.CreatedAt
				if err := s.accounts.store.upsert(ctx, accountKind, replacement.ID, replacement, time.Time{}); err != nil {
					t.Fatal(err)
				}
				waiting := *q
				waiting.Status, waiting.Delegation = reviewWaiting, nil
				if s.reviewOffer(ctx, waiting) != nil {
					t.Fatal("stale session could grant consent for its replacement")
				}
				freshCtx := context.WithValue(ctx, localAccountInstanceKey{}, replacement.InstanceID)
				if s.reviewOffer(freshCtx, waiting) == nil {
					t.Fatal("the replacement account could not create its own consent")
				}
			case "pre-upgrade consent":
				revision := fmt.Sprint(acct.CreatedAt, "/", acct.SessionsAfter, "/", acct.Email)
				q.Delegation.Pin = reviewKey(q.ID, q.WorkPin, q.ServicePin, q.Ranking, q.Route, q.Group, q.Owner, q.Account, q.Namespace, acct.Role, revision)
				if err := s.saveReview(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			s.accounts.cache[acct.ID] = cachedAccount{account: acct, at: time.Now()}
			r.req = gjagent.Request{}
			if err := s.continueQueuedReviews(context.Background(), time.Now()); err != nil {
				t.Fatal(err)
			}
			cur := mustReview(t, s, q.ID)
			if cur.Status != reviewReady || !cur.ManualOnly || cur.Answer != q.Answer || cur.Delegation != nil || r.req.Instruction != "" {
				t.Fatalf("stale consent was not returned for manual continuation: %+v", cur)
			}
		})
	}
}

func serviceReviewConfig(c *Config) {
	c.Agent.ServiceIdentity = gjagent.ServiceIdentityConfig{UserID: "svc_reports", Role: "limited"}
	c.ReviewDelegations = []ReviewDelegation{backgroundOwner("admin_1", "acct_1", "admin")}
}

func TestReviewBackgroundService(t *testing.T) {
	for _, tc := range []string{"granted", "rotated", "profile revoked", "profile changed", "admin revoked"} {
		t.Run(tc, func(t *testing.T) {
			s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
				serviceReviewConfig(c)
				c.ReviewRoutes = []ReviewRoute{{Name: "Finance", Group: "Finance leads"}}
			})
			profile := createOpsAgent(t, s)
			ctx := contextWithUserRole(artifactUserCtx("admin_1"), "admin")
			r := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "Ask?", Review: &gjagent.ReviewProposal{Question: "Which subscriptions count?", Route: "Finance"}}}
			withScriptedAgentRunner(t, r)
			watch := workProfileWatch(t, s, ctx, "", workPrompt, profile)
			first := workTick(t, s, ctx, watch)
			id, th := stringMapValue(first, "review_id"), stringMapValue(first, "thread_id")
			if id == "" || th != profileHomeThreadID("admin_1", profile) {
				t.Fatalf("did not produce home draft: %v routes %v profile %v", first, r.req.ReviewRoutes, r.req.Profile)
			}
			row, err := s.reviewDecision(ctx, "", workSend(id, th))
			if err != nil {
				t.Fatal(err)
			}
			q := answerForBackground(t, s, allowBackground(t, s, ctx, row, "service"))
			r.req = gjagent.Request{}
			r.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Updated revenue"}
			switch tc {
			case "rotated":
				s.conf().Agent.ServiceIdentity.UserID = "changed"
			case "admin revoked":
				s.conf().ReviewDelegations[0].Role = "user"
			case "profile changed", "profile revoked":
				update := `content:"Different instructions"`
				if tc == "profile revoked" {
					update = `runs_as:""`
				}
				if _, err := s.gj().GraphQL(ctx, `mutation { gj_artifacts(where:{id:{eq:"`+profile+`"}},update:{`+update+`}) { id } }`, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			if again := workTick(t, s, ctx, watch); again["review_id"] != id || r.req.Instruction != "" {
				t.Fatalf("second firing ran while queued: %v", again)
			}
			if err := s.continueQueuedReviews(context.Background(), time.Now()); err != nil {
				t.Fatal(err)
			}
			q = mustReview(t, s, id)
			if tc != "granted" {
				if q.Status != reviewReady || !q.ManualOnly || r.req.Instruction != "" {
					t.Fatalf("silent role switch %+v", q)
				}
				return
			}
			run, err := s.runStoreRow(ctx, q.resumeRun())
			who, _ := artifactUserID(r.ctx)
			if err != nil || q.Status != reviewDone || !r.conf.ReadOnly || who != "svc_reports" || runtimeRoleClass(r.ctx) != "limited" || r.req.Profile == nil || len(r.req.History) != 0 || !matchesThreadOwner(run, q.Owner, q.Account) || run["run_as_id"] != who || run["delegated_by"] != q.Owner {
				t.Fatalf("missing delegated receipt: %v %+v %+v", err, run, q)
			}
		})
	}
}

func TestReviewDelegationConfig(t *testing.T) {
	good := backgroundOwner("alice", "org", "user")
	for _, grants := range [][]ReviewDelegation{{good, good}, {backgroundOwner("*", "org", "user")}, {backgroundOwner("alice", "*", "user")}, {backgroundOwner("alice", "", "anon")}, {backgroundOwner("alice", "", "missing")}} {
		c := &Config{}
		c.ReviewDelegations = grants
		if validateReviewDelegations(c) == nil {
			t.Fatalf("accepted %+v", grants)
		}
	}
	c := &Config{}
	c.ReviewDelegations = []ReviewDelegation{good, backgroundOwner("alice", "other", "user")}
	if err := validateReviewDelegations(c); err != nil {
		t.Fatal(err)
	}
}

func TestReviewBackgroundRestart(t *testing.T) {
	for _, stage := range []string{"waiting for worker", "claim before run", "answer before completion"} {
		t.Run(stage, func(t *testing.T) {
			s, ctx, r, q := queuedReview(t)
			if stage != "waiting for worker" {
				q.Status, q.Attempt, q.RetryAt = reviewRunning, 1, time.Now().Add(-time.Minute)
				if err := s.saveReview(ctx, q); err != nil {
					t.Fatal(err)
				}
				if err := s.claimThreadRun(ctx, q.Thread, q.resumeRun()); err != nil {
					t.Fatal(err)
				}
				if stage == "answer before completion" {
					th, err := s.threadStoreRow(ctx, q.Thread)
					if err != nil {
						t.Fatal(err)
					}
					if err := s.insertRun(ctx, th, q.resumeRun()); err != nil {
						t.Fatal(err)
					}
					if _, err := s.appendMessage(ctx, messageSpec{ThreadID: q.Thread, Role: "assistant", Content: "Already finished", Status: gjagent.StatusAnswered, RunID: q.resumeRun(), OwnerID: q.Owner, AccountID: q.Account}); err != nil {
						t.Fatal(err)
					}
				}
			}

			// Build a second independent engine over the same durable store.
			db, replica := newSQLiteWatchServiceWithDBAndOptions(t, s.dbs()["app"], s.conf().Core.Sources[0].Path, 20, func(c *Config) {
				c.Agent.Enabled, c.Agent.Lead.Enabled, c.Core.Threads.Enabled, c.Core.Tasks.Enabled = true, true, true, true
				c.ReviewRoutes = s.conf().ReviewRoutes
				c.ReviewDelegations = s.conf().ReviewDelegations
			})
			if err := replica.initArtifactsBeforeCore(); err != nil {
				t.Fatal(err)
			}
			startSQLiteWatchCore(t, replica, db)
			now := time.Now().Add(time.Hour)
			if _, err := replica.sweepExpiredRuns(context.Background(), now); err != nil {
				t.Fatal(err)
			}
			if err := replica.sweepReviews(context.Background(), now); err != nil {
				t.Fatal(err)
			}
			if err := replica.continueQueuedReviews(context.Background(), now); err != nil {
				t.Fatal(err)
			}
			q = mustReview(t, s, q.ID)
			if q.Status != reviewDone || q.Attempt != 1 || (r.req.Instruction == "") != (stage == "answer before completion") {
				t.Fatalf("unexpected replay after %s: %+v", stage, q)
			}
		})
	}
}

func TestReviewBackgroundWorkerStartsWithThreadSweeper(t *testing.T) {
	s, _, _, q := queuedReview(t)
	ctx, cancel := context.WithCancel(context.Background())
	s.startThreadSweeper(ctx)
	defer func() { cancel(); s.revisionConsumerWG.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if mustReview(t, s, q.ID).Status == reviewDone {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("thread sweeper did not start background continuation")
}
