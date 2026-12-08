package serv

import (
	"strings"
)

func qualifyAllowListName(namespace, name string) string {
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)

	if name == "" || namespace == "" || strings.Contains(name, ".") {
		return name
	}

	return namespace + "." + name
}
