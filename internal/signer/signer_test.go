package signer

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/synthlike/growl/internal/hurl"
)

// script writes a shell script that saves its stdin, arguments and
// environment to dir/<arg or sign>.* and prints out.
func script(t *testing.T, dir, out string) string {
	t.Helper()
	f := filepath.Join(dir, "cmd.sh")
	src := `p=${1:-sign}
cat >` + dir + `/$p.json
echo "$GROWL_PROTOCOL $GROWL_FILE:$GROWL_LINE" >` + dir + `/$p.env
if [ -n "${GROWL_STATE:-}" ]; then
	echo "$p" >>"$GROWL_STATE/log"
	cp "$GROWL_STATE/log" ` + dir + `/$p.log
	echo "$GROWL_STATE" >` + dir + `/state
fi
printf '%s' '` + out + `'
echo note >&2
`
	if err := os.WriteFile(f, []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

var req = hurl.Message{Method: "POST", URL: "http://a/x", Body: []byte("hi\n"),
	Header: http.Header{"B": {"2"}, "A": {"1", "3"}, "Host": {"a"}}}

func TestSign(t *testing.T) {
	dir := t.TempDir()
	var stderr strings.Builder
	c := &Command{Cmd: script(t, dir, `{"headers": [["x-sig", "s"], ["X-Sig", "t"]], "query": [["sig", "1"]], "remove": ["x-mode"], "secrets": ["s"]}`), File: "api.hurl", Stderr: &stderr}
	s, err := c.Sign(context.Background(), 7, req)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"method":"POST","url":"http://a/x","headers":[["A","1"],["A","3"],["B","2"],["Host","a"]],"body":"aGkK"}`
	if got := read(t, dir, "sign.json"); got != want {
		t.Errorf("input:\n%s\nwant\n%s", got, want)
	}
	if got := read(t, dir, "sign.env"); got != "2 api.hurl:7" {
		t.Errorf("env: %s", got)
	}
	if strings.Join(s.Header["X-Sig"], ",") != "s,t" || len(s.Header) != 1 || len(s.Query) != 1 || s.Query[0] != [2]string{"sig", "1"} ||
		!slices.Equal(s.Remove, []string{"x-mode"}) || !slices.Equal(s.Secrets, []string{"s"}) {
		t.Errorf("signed = %+v", s)
	}
	if stderr.String() != "note\n" {
		t.Errorf("stderr %q", stderr.String())
	}

	// Every field is optional.
	if s, err := (&Command{Cmd: `cat >/dev/null; echo '{}'`}).Sign(context.Background(), 1, req); err != nil ||
		len(s.Header) != 0 || s.Query != nil || s.Remove != nil || s.Secrets != nil {
		t.Errorf("empty answer: %+v, %v", s, err)
	}
}

func TestEncrypt(t *testing.T) {
	dir := t.TempDir()
	c := &Command{Cmd: script(t, dir, `{"body": "cmVxdWVzdA==", "headers": [["X-Key", "k"]], "remove": ["B"], "secrets": ["k"]}`), File: "api.hurl"}
	enc, err := c.Encrypt(context.Background(), 3, req)
	if err != nil {
		t.Fatal(err)
	}
	if string(enc.Body) != "request" || enc.Header.Get("X-Key") != "k" || !slices.Equal(enc.Remove, []string{"B"}) || !slices.Equal(enc.Secrets, []string{"k"}) {
		t.Errorf("encrypted = %+v", enc)
	}
	if got := read(t, dir, "request.json"); !strings.Contains(got, `"body":"aGkK"`) {
		t.Errorf("request input: %s", got)
	}

	c.Cmd = script(t, dir, `{"body": "cGxhaW4=", "secrets": ["p"]}`)
	resp := hurl.Message{Status: 200, Header: http.Header{"X-Iv": {"v"}}, Body: []byte{0xff, 0}}
	plain, err := enc.Decrypt(context.Background(), req, resp)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain.Body) != "plain" || !slices.Equal(plain.Secrets, []string{"p"}) {
		t.Errorf("decrypted = %+v", plain)
	}
	got := read(t, dir, "response.json")
	for _, s := range []string{`"request":{"method":"POST"`, `"response":{"status":200,"headers":[["X-Iv","v"]],"body":"/wA="}`} {
		if !strings.Contains(got, s) {
			t.Errorf("response input lacks %s:\n%s", s, got)
		}
	}
	// Both calls share one state directory, gone once closed.
	if log := read(t, dir, "response.log"); log != "request\nresponse" {
		t.Errorf("state log %q", log)
	}
	state := read(t, dir, "state")
	if fi, err := os.Stat(state); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("state directory %s: %v", state, err)
	}
	enc.Close()
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("state directory left behind: %v", err)
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	sign := map[string]string{
		`echo "no key" >&2; exit 2`:                             "exit status 2: no key",
		`echo 'not json'`:                                       "reading its output: ",
		`echo '{"headers": [["a"]]}'`:                           `want each header as [name, value], got ["a"]`,
		`echo '{"header": [["a", "b"]]}'`:                       `reading its output: json: unknown field "header"`,
		`echo '{"headers": [["Content-Length", "1"]]}'`:         "Content-Length can't be set",
		`echo '{"headers": [["Host", "a"], ["host", "b"]]}'`:    "Host can be set once",
		`echo '{"query": [["a"]]}'`:                             `want each query parameter as [name, value], got ["a"]`,
		`echo '{}{}'`:                                           "reading its output: more after the JSON object",
		`echo '{"remove": [""]}'`:                               `want header names to remove, got ""`,
		`echo '{"remove": ["host"]}'`:                           "Host can't be removed",
		`echo '{"remove": ["content-length"]}'`:                 "Content-Length can't be removed",
		`echo '{"headers": [["X-A", "1"]], "remove": ["x-a"]}'`: "X-A can't be both set and removed",
		`echo '{"body": "aGk="}'`:                               `reading its output: json: unknown field "body"`,
	}
	for cmd, want := range sign {
		_, err := (&Command{Cmd: "cat >/dev/null; " + cmd}).Sign(ctx, 1, req)
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("sign %s: got %v, want %s", cmd, err, want)
		}
	}
	encrypt := map[string]string{
		`echo '{"body": "!"}'`:            "request: reading its output: json: cannot unmarshal",
		`echo '{"body": "", "text": ""}'`: `request: want "body" or "text", not both`,
		`echo '{"remove": ["Host"]}'`:     "request: Host can't be removed",
		`echo '{"query": [["a", "b"]]}'`:  `request: reading its output: json: unknown field "query"`,
		`echo "bad $1" >&2; exit 1`:       "request: exit status 1: bad request",
	}
	for cmd, want := range encrypt {
		// The phase goes after the command, so : swallows it here.
		_, err := (&Command{Cmd: "cat >/dev/null; " + cmd + "; :"}).Encrypt(ctx, 1, req)
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("encrypt %s: got %v, want %s", cmd, err, want)
		}
	}
	enc, err := (&Command{Cmd: `cat >/dev/null; [ "$1" = request ] && echo '{}' || echo '{"body": "", "text": ""}'; :`}).Encrypt(ctx, 1, req)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	if _, err := enc.Decrypt(ctx, req, hurl.Message{Status: 200}); err == nil || err.Error() != `response: want "body" or "text", not both` {
		t.Errorf("decrypt with both: %v", err)
	}
}

// TestBodies checks that "body", "text" or neither can give a body in both
// phases, and that an empty one isn't taken for none.
func TestBodies(t *testing.T) {
	ctx := context.Background()
	for answer, want := range map[string]*string{
		`{}`:               nil,
		`{"body": ""}`:     ptr(""),
		`{"text": ""}`:     ptr(""),
		`{"body": "aGk="}`: ptr("hi"),
		`{"text": "é"}`:    ptr("é"),
	} {
		c := &Command{Cmd: `cat >/dev/null; echo '` + answer + `'; :`}
		enc, err := c.Encrypt(ctx, 1, req)
		if err != nil {
			t.Fatalf("%s: %v", answer, err)
		}
		d, err := enc.Decrypt(ctx, req, hurl.Message{Status: 200})
		enc.Close()
		if err != nil {
			t.Fatalf("%s: %v", answer, err)
		}
		for phase, b := range map[string][]byte{"request": enc.Body, "response": d.Body} {
			if want == nil && b != nil || want != nil && (b == nil || string(b) != *want) {
				t.Errorf("%s: %s body %q (nil %v), want %v", answer, phase, b, b == nil, want)
			}
		}
	}
}

func ptr(s string) *string { return &s }
