package skywalking

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRequestDataIsStructuredAndCredentialsAreRemovedBeforeTruncation(t *testing.T) {
	span := Span{Layer: "Http", Tags: []KeyValue{
		{Key: "http.method", Value: "POST"}, {Key: "url", Value: "https://user:private-user-password@api.example/orders?orderId=1912345678901234567&token=private-query-token#private-fragment"},
		{Key: "http.params", Value: "roleId=[1912345678901234567]\npassword=[private form password]"},
		{Key: "http.request.body", Value: `{"userId":1912345678901234567,"nested":{"password":"private-body-password","items":[{"access_token":"private-nested-token","count":2}]},"description":"Bearer private-bearer","payload":"{\"client_secret\":\"private-encoded-secret\"}"}`},
		{Key: "Authorization", Value: "private-header"}, {Key: "db.statement", Value: "private-sql"},
	}}
	r := RequestForSpan(span)
	if r == nil || r.Method != "POST" || r.URL != "https://api.example/orders" || r.BodyState != "captured" || len(r.Parameters) != 4 {
		t.Fatalf("missing request evidence: %+v", r)
	}
	raw, _ := json.Marshal(r)
	for _, private := range []string{"private-user-password", "private-query-token", "private-fragment", "private form password", "private-body-password", "private-nested-token", "private-bearer", "private-encoded-secret", "private-header", "private-sql"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("request leaked %s", private)
		}
	}
	if !strings.Contains(r.Body, `1912345678901234567`) || strings.Contains(r.Body, "1912345678901234700") {
		t.Fatal("request ID rounded", r.Body)
	}
	if !strings.Contains(r.Body, "[已隐藏]") {
		t.Fatal("no redaction marker")
	}
}

func TestParameterFormatsUnknownBodiesAndBounds(t *testing.T) {
	for _, params := range []string{`userId=1912345678901234567&password=private-form`, `{"userId":1912345678901234567,"password":"private-json"}`, "userId=[1912345678901234567]\npassword=[private-multi word]"} {
		r := RequestForSpan(Span{Layer: "Http", Tags: []KeyValue{{Key: "http.params", Value: params}}})
		if r == nil || r.ParameterState != "captured" || len(r.Parameters) != 2 {
			t.Fatal(r)
		}
		raw, _ := json.Marshal(r)
		if strings.Contains(string(raw), "private-") {
			t.Fatal("parameter secret leaked")
		}
	}
	for _, body := range []string{`{"password":"private-incomplete`, "<request><password>private-xml</password></request>", strings.Repeat("x", 65537)} {
		r := RequestForSpan(Span{Layer: "Http", Tags: []KeyValue{{Key: "http.request.body", Value: body}}})
		if r.Body != "" || r.BodyState == "captured" {
			t.Fatal("unsafe body forwarded", r)
		}
	}
	var tags []KeyValue
	for i := 0; i < 70; i++ {
		tags = append(tags, KeyValue{Key: "http.params", Value: "value=" + strings.Repeat("界", 1500)})
	}
	r := RequestForSpan(Span{Layer: "Http", Tags: tags})
	if !r.Truncated || len([]rune(r.Parameters[0].Value)) > 1025 {
		t.Fatal("bounds ignored")
	}
	if RequestForSpan(Span{Layer: "Database", Tags: []KeyValue{{Key: "db.statement", Value: "private-sql"}}}) != nil {
		t.Fatal("SQL exposed as request")
	}
}

func TestInlineCredentialSchemesAndFormBodyDoNotLeak(t *testing.T) {
	r := RequestForSpan(Span{Layer: "Http", Tags: []KeyValue{{Key: "http.params", Value: "note=Authorization%3A+Basic+private-base64"}, {Key: "http.request.body", Value: "payload=Bearer+private-token&password=private-password&orderId=1912345678901234567"}}})
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "private-") {
		t.Fatal("credential leaked")
	}
	if r.BodyState != "captured" || !strings.Contains(r.Body, "1912345678901234567") {
		t.Fatal(r)
	}
}

func TestDubboArgumentsAreOnlyReadForRPCSpansAndRemainText(t *testing.T) {
	args := "ResolveIdentityQuery(memberId=1912345678901234567, tenantId=42)"
	r := RequestForSpan(Span{Layer: "RPCFramework", Component: "Dubbo", Tags: []KeyValue{{Key: "arguments", Value: args}}})
	if r == nil || r.Body != args || r.BodyFormat != "text" {
		t.Fatal(r)
	}
	private := RequestForSpan(Span{Layer: "RPCFramework", Tags: []KeyValue{{Key: "arguments", Value: "Login(password=private-password with spaces, memberId=42)"}}})
	if strings.Contains(private.Body, "private-password") || !strings.Contains(private.Body, "隐藏") {
		t.Fatal("RPC argument leaked")
	}
	if RequestForSpan(Span{Tags: []KeyValue{{Key: "arguments", Value: args}}}) != nil {
		t.Fatal("arbitrary span arguments forwarded")
	}
}
