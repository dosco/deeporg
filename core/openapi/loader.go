package openapi

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// LoadResult contains the loaded operations and non-fatal warnings.
type LoadResult struct {
	Registry *Registry
	Warnings []string
}

// ValidateDocument reports an error when an inline OpenAPI document does not
// parse. Load only warns about a bad spec, so config validation calls this to
// reject a bad inline document before it is applied.
func ValidateDocument(document string) error {
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = false
	_, err := loader.LoadFromData([]byte(document))
	return err
}

// Load parses the supplied source documents. External references are
// disabled so a specification cannot pull in other files or URLs.
func Load(configs map[string]SpecConfig, logger *log.Logger) (*LoadResult, error) {
	res := &LoadResult{Registry: &Registry{}}
	keys := make([]string, 0, len(configs))
	for key := range configs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = false
	for _, key := range keys {
		name := key + " (inline)"
		cfg := configs[key].Clone()
		if strings.TrimSpace(cfg.SourceName) == "" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("openapi: skip %s: no owning api source (add it under sources[].specs)", name))
			continue
		}
		if strings.TrimSpace(cfg.Document) == "" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("openapi: skip %s: missing inline document", name))
			continue
		}
		doc, err := loader.LoadFromData([]byte(cfg.Document))
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("openapi: skip %s: parse error: %v", name, err))
			continue
		}

		// kin-openapi's Validate is strict; we want to be lenient because
		// real-world specs frequently have minor non-conformances we can
		// still extract operations from. Validation failures become
		// warnings, not skips.
		if vErr := doc.Validate(loader.Context); vErr != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("openapi: %s: validation: %v (continuing)", name, vErr))
		}

		baseURL := cfg.BaseURL
		if baseURL == "" && len(doc.Servers) > 0 {
			server := doc.Servers[0]
			baseURL = server.URL
			replacements := make([]string, 0, len(server.Variables)*2)
			for name, variable := range server.Variables {
				if variable != nil {
					replacements = append(replacements, "{"+name+"}", variable.Default)
				}
			}
			baseURL = strings.NewReplacer(replacements...).Replace(baseURL)
		}

		spec := &Spec{
			Key:              key,
			SourceName:       cfg.SourceName,
			SourceDocument:   []byte(cfg.Document),
			Doc:              doc,
			BaseURL:          baseURL,
			Auth:             cfg.Auth,
			Concurrency:      cfg.Concurrency,
			Timeout:          cfg.Timeout,
			MaxRequestBytes:  cfg.MaxRequestBytes,
			MaxResponseBytes: cfg.MaxResponseBytes,
		}

		ops, opWarnings := classifyAll(spec, doc, cfg)
		// A misspelled override can drop an access rule. Refuse the spec
		// instead of exposing the operation with its defaults.
		if len(cfg.Operations) > 0 || len(cfg.Joins) > 0 {
			ids := make(map[string]bool, len(ops))
			for _, op := range ops {
				ids[op.OperationID] = true
			}
			for id := range cfg.Operations {
				if !ids[id] {
					return nil, fmt.Errorf("openapi %s: unknown operation %q", key, id)
				}
			}
			for id := range cfg.Joins {
				if !ids[id] {
					return nil, fmt.Errorf("openapi %s: unknown join operation %q", key, id)
				}
			}
		}
		spec.Operations = ops
		for _, op := range ops {
			if op.Mode == OpModeSkipped {
				spec.SkippedCount++
			}
		}
		res.Warnings = append(res.Warnings, opWarnings...)
		res.Registry.add(spec)

		if logger != nil {
			active := len(ops) - spec.SkippedCount
			logger.Printf("openapi: loaded %s (%d active, %d skipped)", name, active, spec.SkippedCount)
		}
	}

	return res, nil
}
