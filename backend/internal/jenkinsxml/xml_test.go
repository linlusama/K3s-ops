package jenkinsxml

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestJenkinsXML11DeclarationKeepsPayload(t *testing.T) {
	for _, header := range []string{`<?xml version='1.1' encoding='UTF-8'?>`, `<?xml version="1.1" encoding="UTF-8"?>`} {
		raw := header + `<folder><description>literal version='1.1'</description></folder>`
		var doc struct {
			XMLName     xml.Name
			Description string `xml:"description"`
		}
		body := Compatible(raw)
		if e := xml.Unmarshal(body, &doc); e != nil || doc.XMLName.Local != "folder" || doc.Description != "literal version='1.1'" {
			t.Fatal(string(body), e)
		}
	}
	raw := `<script>version="1.1"</script>`
	if strings.Compare(string(Compatible(raw)), raw) != 0 {
		t.Fatal("payload rewritten")
	}
}
