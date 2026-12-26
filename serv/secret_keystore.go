package serv

import (
	"sort"
	"strconv"
	"strings"
)

const secretRefPrefix = "gjsecret://"

func isSecretRef(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), secretRefPrefix)
}

func plaintextSecretUpdatePaths(target any) []string {
	var paths []string
	collectPlaintextSecretUpdatePaths(target, nil, &paths)
	sort.Strings(paths)
	return compactStrings(paths)
}

func collectPlaintextSecretUpdatePaths(v any, path []string, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		if name, _ := x["name"].(string); isSensitiveConfigKey(name) {
			if value, _ := x["value"].(string); shouldSealPlainSecretValue(value) {
				*out = append(*out, strings.Join(append(path, "value"), "."))
			}
		}
		keys := make([]string, 0, len(x))
		for key := range x {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			collectPlaintextSecretUpdatePaths(x[key], append(path, key), out)
		}
	case []any:
		for i, item := range x {
			segment := strconv.Itoa(i)
			if name := namedMapElementName(item); name != "" {
				segment = name
			}
			collectPlaintextSecretUpdatePaths(item, append(path, segment), out)
		}
	case string:
		if (configSecretPathSensitive(path) || sourceCredentialField(path)) && shouldSealPlainSecretValue(x) {
			*out = append(*out, strings.Join(path, "."))
		}
	}
}

func namedMapElementName(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	name, _ := m["name"].(string)
	return sanitizeSecretRefSegment(name)
}

func shouldSealPlainSecretValue(value string) bool {
	value = strings.TrimSpace(value)
	return value != ""
}

func sanitizeSecretRefSegment(segment string) string {
	segment = strings.TrimSpace(segment)
	if segment == "" {
		return ""
	}
	replacer := strings.NewReplacer("/", "_", "\\", "_", "\x00", "_")
	return replacer.Replace(segment)
}

func configSecretPathSensitive(path []string) bool {
	if len(path) == 0 {
		return false
	}
	return isSensitiveConfigKey(path[len(path)-1])
}

// Walk the same JSON-shaped values for a stored document and a connector
// copy. Map keys, including operation names, are case sensitive.
type secretStringTransform func(path []string, value string) (string, error)

func transformConfigSecretStrings(source map[string]any, fn secretStringTransform) error {
	// All other credentials bind to the stored connection reference. Seal
	// the connection first and defer replacing its reference during hydration.
	if dsn, ok := source["connection_string"].(string); ok && dsn != "" {
		next, err := fn([]string{"connection_string"}, dsn)
		if err != nil {
			return err
		}
		if isSecretRef(next) {
			source["connection_string"] = next
		} else {
			defer func() { source["connection_string"] = next }()
		}
	}
	var walk func(any, []string) (any, error)
	walk = func(value any, path []string) (any, error) {
		switch x := value.(type) {
		case map[string]any:
			for k, v := range x {
				if len(path) == 0 && k == "connection_string" {
					continue
				}
				next, err := walk(v, append(path, k))
				if err != nil {
					return nil, err
				}
				x[k] = next
			}
		case []any:
			for i, v := range x {
				next, err := walk(v, append(path, strconv.Itoa(i)))
				if err != nil {
					return nil, err
				}
				x[i] = next
			}
		case string:
			if x != "" && (sourceCredentialField(path) || isSecretRef(x)) {
				return fn(path, x)
			}
		}
		return value, nil
	}
	_, err := walk(source, nil)
	return err
}

func compactStrings(values []string) []string {
	if len(values) == 0 {
		return values
	}
	out := values[:0]
	var prev string
	for i, value := range values {
		if i == 0 || value != prev {
			out = append(out, value)
			prev = value
		}
	}
	return out
}
