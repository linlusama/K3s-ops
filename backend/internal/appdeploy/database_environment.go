package appdeploy

import (
	"regexp"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

var databaseEnvironmentName = regexp.MustCompile(`^(DB|MYSQL|SPRING_DATASOURCE)_[A-Z0-9_]+$`)

// RequiredDatabaseEnvironment reads active configuration values rather than
// comments. A nested fallback is conditional: it must not make DB_HOST required
// when DB_JDBC_URL was explicitly supplied by the application.
func RequiredDatabaseEnvironment(content, extension string) []string {
	values := []string{}
	if extension == "properties" {
		for _, line := range strings.Split(content, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
				continue
			}
			if at := strings.IndexAny(line, "=:"); at >= 0 {
				values = append(values, strings.TrimSpace(line[at+1:]))
			}
		}
	} else {
		var document any
		if yaml.Unmarshal([]byte(content), &document) != nil {
			return nil // Existing configuration validation owns syntax errors.
		}
		var walk func(any)
		walk = func(value any) {
			switch value := value.(type) {
			case map[string]any:
				for _, child := range value {
					walk(child)
				}
			case []any:
				for _, child := range value {
					walk(child)
				}
			case string:
				values = append(values, value)
			}
		}
		walk(document)
	}
	seen := map[string]bool{}
	for _, text := range values {
		for {
			start := strings.Index(text, "${")
			if start < 0 {
				break
			}
			depth, end := 1, start+2
			for end < len(text) && depth > 0 {
				if strings.HasPrefix(text[end:], "${") {
					depth++
					end += 2
				} else {
					if text[end] == '}' {
						depth--
					}
					end++
				}
			}
			if depth != 0 {
				break
			}
			name := text[start+2 : end-1]
			if databaseEnvironmentName.MatchString(name) {
				seen[name] = true
			}
			text = text[end:]
		}
	}
	result := []string{}
	for name := range seen {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}
