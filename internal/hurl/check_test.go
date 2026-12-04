package hurl

import (
	"errors"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	src := `POST {{url}}/login?id={{newUuid}}
[FormParams]
user: {{user}}
HTTP 200
X-Seen: {{token}}
[Captures]
token: jsonpath "$.token"
again: header "X" regex "({{token}})"
[Asserts]
jsonpath "$.token" == "{{token}}"
jsonpath "$.n" == {{n}}
jsonpath "$.s" matches /{{literal}}/

GET {{url}}/orders/{{token}}
X-Missing: {{missing}} {{missing}}
HTTP 200

POST {{url}}/soap
<a>{{xml}}</a>
`
	es, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Vars: map[string]any{"url": "u"}, Lookup: func(k string) (string, bool) { return "", k == "user" }}
	err = r.Check(es)
	var got []string
	for _, e := range err.(interface{ Unwrap() []error }).Unwrap() {
		var he *Error
		if !errors.As(e, &he) || he.Code != ExitRuntime {
			t.Fatalf("%v is not a runtime *Error", e)
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(he.Msg, "undefined variable "), " ")
		got = append(got, he.Error()[:strings.Index(he.Error(), ":")]+" "+name)
	}
	// An entry's own captures count for its asserts, not its captures or
	// header lines; each name is reported once, at its first use in the
	// order a run fills templates (captures before header lines); /regex/
	// literals and XML bodies hold no templates.
	want := "8 token, 11 n, 15 missing"
	if strings.Join(got, ", ") != want {
		t.Errorf("got %s\nwant %s", strings.Join(got, ", "), want)
	}
}

func TestCheckLine(t *testing.T) {
	es, err := Parse("POST http://x\nHTTP 200\n[Captures]\ntoken: body\n\nGET http://x/{{token}}\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := (&Runner{}).Check(es); err != nil {
		t.Errorf("whole file: %v", err)
	}
	// Run alone, the second request would lack the capture, and says so.
	r := &Runner{CapturedAt: CapturedAt(es[:1])}
	err = r.Check(es[1:])
	if err == nil || !strings.Contains(err.Error(), "6: undefined variable token (captured by the request at line 1; run up to here with -to)") {
		t.Errorf("got %v", err)
	}
}
