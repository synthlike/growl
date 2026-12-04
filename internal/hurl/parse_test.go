package hurl

import (
	"errors"
	"strings"
	"testing"
)

const orders = `# Create an order, then read it back
POST {{API_URL}}/orders
Authorization: Bearer {{API_TOKEN}}
[Query]
dry: false
{
  "sku": "demo-widget",
  "note": "a } in a string",
  "quantity": 1
}
HTTP 201
Location: /orders/1

GET {{API_URL}}/orders/1
HTTP/2 *

DELETE {{API_URL}}/orders/1
` + "```" + `
plain
text
` + "```" + `
`

func TestParse(t *testing.T) {
	es, err := Parse(orders)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 3 {
		t.Fatalf("got %d entries, want 3", len(es))
	}
	e := es[0]
	if e.Line != 2 || e.Method != "POST" || e.URL != "{{API_URL}}/orders" {
		t.Errorf("request = %d %s %s", e.Line, e.Method, e.URL)
	}
	if len(e.Headers) != 1 || e.Headers[0] != (Pair{3, "Authorization", "Bearer {{API_TOKEN}}"}) {
		t.Errorf("headers = %v", e.Headers)
	}
	if len(e.Query) != 1 || e.Query[0] != (Pair{5, "dry", "false"}) {
		t.Errorf("query = %v", e.Query)
	}
	if e.Body == nil || !e.Body.JSON || e.Body.Line != 6 || !strings.HasSuffix(e.Body.Text, "\n}") {
		t.Errorf("body = %+v", e.Body)
	}
	r := e.Response
	if r == nil || r.Line != 11 || r.Status != 201 || r.Version != "" || len(r.Headers) != 1 || r.Headers[0].Line != 12 {
		t.Errorf("response = %+v", r)
	}
	if r := es[1].Response; r == nil || r.Version != "2" || r.Status != 0 {
		t.Errorf("wildcard response = %+v", r)
	}
	if b := es[2].Body; b == nil || b.JSON || b.Text != "plain\ntext\n" {
		t.Errorf("text body = %+v", b)
	}
}

func TestParseErrors(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"hello", `1: want a request line like GET https://example.com, got "hello"`},
		{"GET http://x\n[Options]\nverbose: true", "2: [Options] is not supported"},
		{"GET http://x\nHTTP 200\n[Captures]\nid jsonpath \"$.id\"", `4: want a capture like id: jsonpath "$.id", got "id jsonpath \"$.id\""`},
		{"GET http://x\nHTTP 200\n[Query]", "3: [Query] belongs to the request, before the HTTP line"},
		{"GET http://x\n[Captures]", "2: [Captures] goes after the HTTP line"},
		{"POST http://x\n{\n\"a\": 1", "2: unterminated JSON body"},
		{"POST http://x\n<a>\nHTTP 200", "2: unterminated XML body"},
		{"POST http://x\n<a>\n</b>", "3: XML body: element <a> closed by </b>"},
		{"POST http://x\n<a/> x", `2: unexpected "x" after the XML body`},
		{"POST http://x\n<a x='1' x='2'/>", "2: XML body: attribute x given twice"},
		{"POST http://x\n<!-- c -->\n<?xml version=\"1.0\"?><a/>", "3: XML body: the XML declaration must come first"},
		{"POST http://x\n<?xml version=\"1.0\"?>\nHTTP 200", "3: XML body: text before the root element"},
		{"POST http://x\n<?xml version=\"1.0\" encoding=\"KOI8-R\"?><a/>", `2: XML encoding "KOI8-R" is not supported; use UTF-8`},
		{"POST http://x\n<!-- c -->", "2: XML body has no root element"},
		{"POST http://x\nfile,data.bin;", "2: file bodies are not supported"},
		{"GET http://x\nHTTP 200\n{}", "3: response body asserts are not supported yet"},
		{"GET http://x\nHTTP 200\nnot a header", `3: unexpected "not a header" (want a header, section, body, HTTP line or the next request)`},
		// hurl drops the second of two aliased sections; growl says so.
		{"POST http://x\n[Form]\na: 1\n[FormParams]\nb: 2", "4: [FormParams] appears twice in this request"},
		{"GET http://x\n[BasicAuth]\na: 1\nb: 2", "4: [BasicAuth] takes one user: password line"},
		{"POST http://x\n[FormParams]\na: 1\n`x`", "4: a body can't go with the [FormParams] at line 2"},
		{"GET http://x\n[Query]\na\\:b: 1", "3: escapes in keys are not supported"},
		{"GET http://x\n[Query]\na b: 1", `3: want key: value, got "a b: 1"`},
		{"GET http://x\nX: a\\q", `2: unknown escape \q`},
		{"GET http://x\nX: a\\u{110000}", `2: bad escape \u{110000}`},
	} {
		_, err := Parse(tc.src)
		var e *Error
		if !errors.As(err, &e) || e.Error() != tc.want || e.Code != ExitParse {
			t.Errorf("Parse(%q) = %v, want %s", tc.src, err, tc.want)
		}
	}
}

func TestParseValues(t *testing.T) {
	es, err := Parse("POST http://x\nX: a # c\n[BasicAuth]\nbob:  p\\#w\\t  # c\n[FormParams]\n{{k}}: \\u{41}\\\\\n")
	if err != nil {
		t.Fatal(err)
	}
	e := es[0]
	if e.Headers[0].Value != "a" {
		t.Errorf("header = %q", e.Headers[0].Value)
	}
	if e.Auth == nil || *e.Auth != (Pair{4, "bob", "p#w\t"}) {
		t.Errorf("auth = %+v", e.Auth)
	}
	if len(e.Form) != 1 || e.Form[0] != (Pair{6, "{{k}}", `A\`}) {
		t.Errorf("form = %+v", e.Form)
	}
}

func TestParseJSONArrayIsNotASection(t *testing.T) {
	es, err := Parse("POST http://x\n[true]\n")
	if err != nil || es[0].Body == nil || es[0].Body.Text != "[true]" {
		t.Fatalf("got %+v, %v", es, err)
	}
}

func TestPick(t *testing.T) {
	es, _ := Parse(orders)
	for line, want := range map[int]int{1: 0, 2: 0, 13: 0, 14: 1, 15: 1, 17: 2, 99: 2} {
		if got := Pick(es, line); got != want {
			t.Errorf("Pick(%d) = %d, want %d", line, got, want)
		}
	}
}

func TestParseLineComments(t *testing.T) {
	es, err := Parse("GET https://x/a # one\nHTTP 201# two\n[Asserts] # three\nstatus == 201\n")
	if err != nil {
		t.Fatal(err)
	}
	e := es[0]
	if e.URL != "https://x/a" || e.Response == nil || e.Response.Status != 201 || len(e.Response.Asserts) != 1 {
		t.Errorf("entry = %+v, response = %+v", e, e.Response)
	}
}

func TestParseXML(t *testing.T) {
	src := "POST http://x\n  <?xml version=\"1.0\"?>\n<a x=\"{{v}}\">\n# text, not a comment\n<![CDATA[ </a> ]]></a>  # c\nHTTP 200\n\nPOST http://y\n<b/>\n"
	es, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	want := "<?xml version=\"1.0\"?>\n<a x=\"{{v}}\">\n# text, not a comment\n<![CDATA[ </a> ]]></a>"
	if b := es[0].Body; len(es) != 2 || b == nil || !b.XML || b.JSON || b.Line != 2 || b.Text != want {
		t.Errorf("body = %+v", es[0].Body)
	}
	if r := es[0].Response; r == nil || r.Line != 6 {
		t.Errorf("response = %+v", r)
	}
	if b := es[1].Body; b == nil || b.Text != "<b/>" {
		t.Errorf("second body = %+v", b)
	}
}
