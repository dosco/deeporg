package serv

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"sync"
)

// The compiler also uses its FS interface for intermediate discovery results.
// Keep them process-local. Nothing resolves against an OS directory. BasePath
// is solely the base for explicit data connectors, e.g. the demo's documents.
type runtimeAssets struct {
	mu           sync.RWMutex
	root         string
	values       artifactGraphQLFS
	organization *operatingSettings
	measures     []measureBinding
}

func (s *graphjinService) initFS() error {
	s.fs = &runtimeAssets{root: s.conf().DataDir, values: artifactGraphQLFS{data: map[string][]byte{}}}
	return nil
}

func (a *runtimeAssets) BasePath() string { return a.root }
func (a *runtimeAssets) Get(name string) ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.values.Get(name)
}
func (a *runtimeAssets) Exists(name string) (bool, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.values.Exists(name)
}
func (a *runtimeAssets) List(name string) ([]string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.values.List(name)
}
func (a *runtimeAssets) Delete(name string) error {
	return a.store(name, nil, true)
}

func (a *runtimeAssets) Put(name string, data []byte) error {
	return a.store(name, data, false)
}

func (a *runtimeAssets) store(name string, data []byte, remove bool) error {
	key := artifactFSKey(name)
	if strings.HasPrefix(key, "/queries/") || strings.HasPrefix(key, "/workflows/") || strings.HasPrefix(key, "/specs/") {
		return fs.ErrPermission
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if remove {
		delete(a.values.data, key)
		return nil
	}
	if a.values.data == nil {
		a.values.data = map[string][]byte{}
	}
	a.values.data[key] = append([]byte(nil), data...)
	return nil
}

// OptionDemoAssets supplies compiled read-only examples to an isolated demo.
// A real installation accepts no deployment-level query or workflow assets.
func OptionDemoAssets(assets map[string][]byte) Option {
	return func(s *graphjinService) error {
		a, ok := s.fs.(*runtimeAssets)
		if !ok || s.conf().storePath != "" {
			return fmt.Errorf("demo assets require an isolated demo")
		}
		for name, b := range assets {
			if name == "measures.json" {
				if err := json.Unmarshal(b, &a.measures); err != nil {
					return fmt.Errorf("read demo source measures: %w", err)
				}
				if err := checkMeasureBindings(a.measures); err != nil {
					return fmt.Errorf("demo source measures: %w", err)
				}
				continue
			}
			if name == "organization.json" {
				var profile operatingSettings
				if err := json.Unmarshal(b, &profile); err != nil {
					return fmt.Errorf("read demo organization: %w", err)
				}
				if err := validateOrganization(profile, false); err != nil {
					return fmt.Errorf("demo organization: %w", err)
				}
				a.organization = &profile
				continue
			}
			key := artifactFSKey(name)
			if !strings.HasPrefix(key, "/queries/") && !strings.HasPrefix(key, "/workflows/") && !strings.HasPrefix(key, "/specs/") {
				return fmt.Errorf("unsupported demo asset")
			}
			a.values.data[key] = append([]byte(nil), b...)
		}
		return nil
	}
}

// assetStore is private to the service. Runtime snapshots and read-only
// demo examples are kept in memory, separately from installation settings.
type assetStore interface {
	Get(string) ([]byte, error)
	Put(string, []byte) error
	Exists(string) (bool, error)
	List(string) ([]string, error)
}
