// Package jenkinsxml handles Jenkins/XStream's XML 1.1 declarations for configuration metadata.
package jenkinsxml

import "strings"

// Compatible changes only the XML declaration; scripts, descriptions and encrypted values stay intact.
func Compatible(raw string) []byte {
	if strings.HasPrefix(raw, "<?xml") {
		if end := strings.Index(raw, "?>"); end >= 0 && end < 200 {
			header := raw[:end]
			header = strings.ReplaceAll(header, `version='1.1'`, `version='1.0'`)
			header = strings.ReplaceAll(header, `version="1.1"`, `version="1.0"`)
			return []byte(header + raw[end:])
		}
	}
	return []byte(raw)
}
