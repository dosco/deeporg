package serv

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	schedulerTickPath    = "/internal/deeporg/tick"
	schedulerTokenHeader = "X-DeepORG-Tick-Token"
	schedulerTickTimeout = 15 * time.Minute
)

type schedulerConfig struct {
	external bool
	oneShot  bool
	http     bool
	token    [sha256.Size]byte
}

type schedulerRuntime struct {
	config schedulerConfig
	tick   sync.Mutex
}

func configureScheduler(oneShot bool) (schedulerConfig, error) {
	mode := strings.TrimSpace(os.Getenv("DEEPORG_SCHEDULER_MODE"))
	token := os.Getenv("DEEPORG_SCHEDULER_TICK_TOKEN")
	cfg := schedulerConfig{oneShot: oneShot}
	switch mode {
	case "", "internal":
		if token != "" && !oneShot {
			return cfg, errors.New("DEEPORG_SCHEDULER_TICK_TOKEN requires DEEPORG_SCHEDULER_MODE=external")
		}
	case "external":
		cfg.external = true
	default:
		return cfg, errors.New("DEEPORG_SCHEDULER_MODE must be internal or external")
	}
	cfg.external = cfg.external || oneShot
	if cfg.external && os.Getenv("DEEPORG_TASK_QUEUE") != "" {
		return cfg, errors.New("external scheduling and DEEPORG_TASK_QUEUE are separate execution modes; unset DEEPORG_TASK_QUEUE for external scheduling")
	}
	if token != "" && !oneShot {
		if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
			return cfg, errors.New("DEEPORG_SCHEDULER_TICK_TOKEN must be at least 32 characters without whitespace")
		}
		cfg.http = true
		cfg.token = sha256.Sum256([]byte(token))
	}
	return cfg, nil
}

func (s *graphjinService) externalScheduler() bool {
	return s.liveService().scheduler.config.external
}

func (s *graphjinService) logSchedulerSetup() {
	if s.externalScheduler() {
		if s.scheduler.config.http {
			s.log.Warnf("External scheduling is enabled. Configure a recurring POST to %s with the %s header and verify a 204 response. See https://deeporg.io/configure/environment-production/#external-scheduling.", schedulerTickPath, schedulerTokenHeader)
		} else {
			s.log.Warn("External scheduling is enabled. Run deeporg tick from cron or set DEEPORG_SCHEDULER_TICK_TOKEN to enable HTTP ticks. See https://deeporg.io/configure/environment-production/#external-scheduling.")
		}
	} else if os.Getenv("K_SERVICE") != "" {
		s.log.Warn("Cloud Run detected. Scheduled DeepORG work needs an always-running worker or an external tick. See https://deeporg.io/configure/environment-production/#external-scheduling.")
	}
}

// RunSchedulerTick opens an installation, processes its due work once and
// closes it. The caller supplies the same store and configuration as serve.
func RunSchedulerTick(ctx context.Context, conf *Config, options ...Option) (int, error) {
	options = append(options, func(s *graphjinService) error {
		s.scheduler.config.oneShot = true
		return nil
	})
	hs, err := NewGraphJinService(conf, options...)
	if err != nil {
		return 0, err
	}
	defer hs.Close() //nolint:errcheck
	return hs.Load().(*graphjinService).runSchedulerTick(ctx)
}

func (s *graphjinService) schedulerTickHTTP(w http.ResponseWriter, r *http.Request) {
	cfg := s.scheduler.config
	if !cfg.http {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	headers := r.Header.Values(schedulerTokenHeader)
	if len(headers) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	token := sha256.Sum256([]byte(headers[0]))
	if subtle.ConstantTimeCompare(token[:], cfg.token[:]) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	// The normal server write timeout is shorter than an agent turn.
	ctx, cancel := context.WithTimeout(r.Context(), schedulerTickTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(deadline.Add(5 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if _, err := s.runSchedulerTick(ctx); err != nil {
		s.log.Warnf("external scheduler tick failed: %s", redactRuntimeError(err))
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *graphjinService) runSchedulerTick(ctx context.Context) (int, error) {
	defer s.useRuntime()()
	if s.gj() == nil || s.conf().artifactSourceReadOnly() {
		return 0, errors.New("the scheduler needs a ready engine and writable installation store")
	}
	watches := s.watchesEnabled() && s.conf().Core.EffectiveWatchesConfig().Runner == "all"
	if watches {
		if _, _, _, _, ok := s.watchDB(); !ok {
			return 0, errors.New("the scheduler could not open the watch store")
		}
	}
	if !watches && !s.tasksEnabled() && !s.approvalsEnabled() {
		return 0, errors.New("scheduled work is disabled in this installation")
	}
	tick := &s.liveService().scheduler.tick
	if !tick.TryLock() {
		return 0, errors.New("a scheduler tick is already in progress on this replica")
	}
	defer tick.Unlock()

	now := time.Now().UTC()
	fired := 0
	var errs error
	run := func(name string, step func() error) {
		if ctx.Err() != nil {
			return
		}
		if err := step(); err != nil {
			errs = errors.Join(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	if watches {
		if s.threadsEnabled() {
			run("settle expired routine runs", func() error {
				_, err := s.sweepExpiredRuns(ctx, now, gql.Like("id", watchRoutineRunPrefix+"%"))
				return err
			})
		}
		run("expire watch permissions", func() error { return s.expireEphemeralWatches(ctx) })
		run("recover interrupted deliveries", func() error { return s.recoverWatchClaims(ctx, now) })
		run("fire due watches", func() error {
			sweep, err := s.sweepWatchSchedules(ctx, now)
			fired = sweep.Fired
			return err
		})
		run("deliver watch events", func() error { return s.processPendingWatchDeliveries(ctx) })
		run("deliver due digests", func() error {
			_, err := s.sweepWatchDigests(ctx, now)
			return err
		})
	}
	if s.tasksEnabled() {
		run("verify tasks", func() error {
			_, err := s.sweepTaskVerifications(ctx, now)
			return err
		})
	}
	if s.approvalsEnabled() {
		run("check approval outcomes", func() error {
			_, err := s.sweepOutcomeChecks(ctx, now)
			return err
		})
	}
	return fired, errors.Join(errs, ctx.Err())
}
