package serv

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"gopkg.in/yaml.v3"
)

// A source belongs to the installation. References are random, and the
// encryption key binds each value to its exact source, field and reference.
// A reference alone never grants access to the corresponding value.
func sourceCredentialKey(key, name string, path []string, ref string) string {
	scope, _ := json.Marshal([]any{name, path, ref})
	return DeriveStoreSecret(key, "source-credential/"+string(scope))
}

func sourceCredentialField(path []string) bool {
	if len(path) == 0 {
		return false
	}
	switch strings.ToLower(path[len(path)-1]) {
	case "credentials_json", "server_cert", "client_cert", "client_key", "private_key_pem", "key_passphrase", "password", "connection_string", "token", "key_value", "client_secret", "api_key":
		return true
	}
	// An OpenAPI token exchange may use bespoke header and body names.
	for i, p := range path {
		if strings.EqualFold(p, "auth") && i+1 < len(path) {
			for _, k := range path[i+1:] {
				if strings.EqualFold(k, "headers") || strings.EqualFold(k, "body") {
					return true
				}
			}
		}
	}
	return false
}

func storedCredentials(ctx context.Context, st *sqlAuthStore) (map[string]string, error) {
	row, err := st.get(ctx, storedConfigKind, storedConfigID)
	if err != nil || row == nil {
		return nil, err
	}
	var record storedConfigRecord
	if err := json.Unmarshal(row.data, &record); err != nil {
		return nil, err
	}
	return record.Credentials, nil
}

func resolveSourceCredential(secrets map[string]string, key, name string, path []string, ref string) (string, error) {
	if !sourceCredentialField(path) || strings.TrimSpace(key) == "" {
		return "", fmt.Errorf("source credential reference is missing or invalid")
	}
	if secrets[ref] == "" {
		// Concurrent replacement removes retired secrets before the staged
		// connector is built. Report the same conflict as a lost version check.
		return "", fmt.Errorf("%w or source credential reference is invalid", ErrStoredConfigChanged)
	}
	value, err := openStoredConfig(sourceCredentialKey(key, name, path, ref), secrets[ref])
	if err != nil {
		return "", fmt.Errorf("source credential reference does not match this source and field")
	}
	return value, nil
}

func credentialSlot(scope string, path []string) string {
	data, _ := json.Marshal([]any{scope, path})
	return string(data)
}

// prepareStoredConfig keeps only the credentials referenced by the new
// document. A losing CAS writer cannot overwrite a key or leak a new record.
func prepareStoredConfig(ctx context.Context, st *sqlAuthStore, key, doc string, refs map[string]string) (*storedConfigRecord, error) {
	return prepareConfigRecord(ctx, key, doc, refs, func() (map[string]string, error) {
		return storedCredentials(ctx, st)
	})
}

func prepareConfigRecord(ctx context.Context, key, doc string, refs map[string]string, credentials func() (map[string]string, error)) (*storedConfigRecord, error) {
	settings, err := parseStoredConfig(doc)
	if err != nil {
		return nil, err
	}
	record := &storedConfigRecord{Credentials: map[string]string{}}
	record.accessAudit, _ = ctx.Value(installationAccessDraftKey{}).(*installationAccessAudit)
	var previous map[string]string
	changed := false
	sources, _ := settings["sources"].([]any)
	for _, entry := range sources {
		source, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected a source object")
		}
		name, _ := source["name"].(string)
		name = strings.TrimSpace(name)
		for field, value := range source {
			if field != strings.ToLower(field) {
				return nil, fmt.Errorf("expected lowercase source field %q", field)
			}
			if sourceCredentialField([]string{field}) && value != nil {
				if _, ok := value.(string); !ok {
					return nil, fmt.Errorf("source credential must be a string")
				}
			}
		}
		err = transformConfigSecretStrings(source, func(path []string, value string) (string, error) {
			if value == "" {
				return value, nil
			}
			if name == "" {
				return "", fmt.Errorf("a credential requires a named source")
			}
			if isSecretRef(value) {
				if previous == nil {
					previous, err = credentials()
					if err != nil {
						return "", err
					}
				}
				if _, err := resolveSourceCredential(previous, key, sourceCredentialScope(source, path), path, value); err != nil {
					return "", err
				}
				record.Credentials[value] = previous[value]
				return value, nil
			}
			ref := secretRefPrefix + rand.Text()
			sealed, err := sealStoredConfig(sourceCredentialKey(key, sourceCredentialScope(source, path), path, ref), value)
			if err != nil {
				return "", err
			}
			if refs != nil {
				refs[credentialSlot(sourceCredentialScope(source, path), path)] = ref
			}
			record.Credentials[ref] = sealed
			changed = true
			return ref, nil
		})
		if err != nil {
			return nil, err
		}
	}
	var extracted bool
	record.roles, extracted, err = splitCompilerRules(settings, key)
	if err != nil {
		return nil, err
	}
	record.Format = storedConfigurationFormat
	record.sources, record.SourcesPresent, err = splitStoredSources(settings, key)
	if err != nil {
		return nil, err
	}
	record.SourceCount = len(record.sources)
	record.CompilerRuleCount = len(record.roles)
	changed = changed || extracted || record.SourcesPresent

	if changed {
		data, err := yaml.Marshal(settings)
		if err != nil {
			return nil, err
		}
		doc = string(data)
	}
	record.Sealed, err = sealStoredConfig(key, doc)
	if err != nil {
		return nil, err
	}
	return record, nil
}

// Only the connector copy receives plaintext. Rebuild the generated
// database and API maps from the transformed sources, just as at startup.
func (s *graphjinService) transformSources(conf *core.Config, fn func(string, []string, string) (string, error)) error {
	changed := false
	for i, src := range conf.Sources {
		data, err := sourceConfigMap(src)
		if err != nil {
			return err
		}
		updated := false
		err = transformConfigSecretStrings(data, func(path []string, value string) (string, error) {
			next, err := fn(sourceCredentialScope(data, path), path, value)
			if next != value {
				updated = true
			}
			return next, err
		})
		if err != nil {
			return err
		}
		if updated {
			parsed, err := parseSourceConfigList([]any{data})
			if err != nil {
				return err
			}
			conf.Sources[i] = parsed[0]
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return renormalizeCoreSourcesWithManagedArtifacts(s.conf().managedArtifactStore, conf)
}

// A credential cannot be redirected to a different host or API by editing
// the nonsecret fields around a reference. A move requires a fresh value.
func sourceCredentialScope(source map[string]any, path []string) string {
	parts := []string{}
	for _, k := range []string{"name", "kind", "type", "host", "port", "user", "dbname", "server_name"} {
		v := source[k]
		if v == nil || (k == "port" && fmt.Sprint(v) == "0") {
			v = ""
		}
		parts = append(parts, strings.TrimSpace(fmt.Sprint(v)))
	}
	if len(path) != 1 || path[0] != "connection_string" {
		dsn, _ := source["connection_string"].(string)
		parts = append(parts, dsn)
	}
	if len(path) > 2 && path[0] == "specs" {
		specs, _ := source["specs"].(map[string]any)
		spec, _ := specs[path[1]].(map[string]any)
		auth, _ := spec["auth"].(map[string]any)
		for _, v := range []any{spec["base_url"], spec["document"], auth["token_url"]} {
			text, _ := v.(string)
			parts = append(parts, text)
		}
	}
	raw, _ := json.Marshal(parts)
	return string(raw)
}

func (s *graphjinService) hydrateCoreConfigSecrets(conf *core.Config) error {
	var secrets map[string]string
	return s.transformSources(conf, func(scope string, path []string, value string) (string, error) {
		if !isSecretRef(value) {
			return value, nil
		}
		if secrets == nil {
			if !s.hasConfigStore() {
				return "", fmt.Errorf("source credential requires the installation store")
			}
			ctx := context.Background()
			st := s.configStore()
			if st == nil {
				opened, done, err := openStoreSettings(ctx, s.conf().storePath)
				if err != nil {
					return "", err
				}
				defer done()
				st = opened
			}
			var err error
			secrets, err = storedCredentials(ctx, st)
			if err != nil {
				return "", err
			}
		}
		return resolveSourceCredential(secrets, s.conf().storeSealKey, scope, path, value)
	})
}
