package hurl

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func rot(b []byte) []byte {
	return bytes.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return 'a' + (r-'a'+13)%26
		case r >= 'A' && r <= 'Z':
			return 'A' + (r-'A'+13)%26
		}
		return r
	}, b)
}

// rot13 "encrypts" bodies with rot13 and records what it saw.
type rot13 struct {
	saw     Message // the request it encrypted
	sent    Message // the request Decrypt was given
	closed  int
	failing string // a URL part that makes Encrypt fail
}

func (e *rot13) Name() string { return "rot13" }

func (e *rot13) Encrypt(_ context.Context, line int, m Message) (*Encrypted, error) {
	if e.failing != "" && strings.Contains(m.URL, e.failing) {
		return nil, errors.New("no key")
	}
	e.saw = m
	return &Encrypted{
		Body:   rot(m.Body),
		Header: http.Header{"Content-Type": {"text/rot13"}, "X-Key": {"k"}},
		Close:  func() { e.closed++ },
		Decrypt: func(_ context.Context, req, resp Message) (*Decrypted, error) {
			e.sent = req
			if resp.Header.Get("X-Encrypted") == "" {
				return &Decrypted{}, nil
			}
			return &Decrypted{Body: rot(resp.Body)}, nil
		},
	}, nil
}

// headerSigner signs with the method and body it sees, and records it.
type headerSigner struct{ saw []Message }

func (s *headerSigner) Name() string { return "sig" }

func (s *headerSigner) Sign(_ context.Context, line int, m Message) (*Signed, error) {
	s.saw = append(s.saw, m)
	if strings.Contains(m.URL, "fail") {
		return nil, errors.New("no key")
	}
	return &Signed{
		Header: http.Header{"X-Sig": {m.Method + " " + string(m.Body)}, "Host": {"signed.example"}},
		Query:  [][2]string{{"sig", "a b"}},
	}, nil
}

func TestRunEncryptAndSign(t *testing.T) {
	var got *http.Request
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
		w.Header().Set("X-Encrypted", "yes")
		io.WriteString(w, `{"anzr": "Qhar"}`) // {"name": "Dune"}
	}))
	defer srv.Close()
	e, s := &rot13{}, &headerSigner{}
	var out strings.Builder
	r := &Runner{Client: NewClient(0), Out: &out, Encrypter: e, Signer: s}
	es, err := Parse("POST " + srv.URL + "/x?a=1\nHost: orig.example\n`hello`\n" +
		"HTTP 200\nX-Encrypted: yes\n[Asserts]\njsonpath \"$.name\" == \"Dune\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background(), es[0]); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	// The encrypter sees the plain request, Host included.
	if string(e.saw.Body) != "hello" || e.saw.Header.Get("Host") != "orig.example" {
		t.Errorf("encrypter saw %+v", e.saw)
	}
	// The signer sees the encrypted request.
	if m := s.saw[0]; string(m.Body) != "uryyb" || m.Header.Get("X-Key") != "k" || m.Header.Get("Content-Type") != "text/rot13" {
		t.Errorf("signer saw %+v", m)
	}
	// The server gets both, and the signer's query after the URL's.
	if body != "uryyb" || got.Header.Get("X-Sig") != "POST uryyb" || got.Host != "signed.example" ||
		got.URL.RawQuery != "a=1&sig=a%20b" || got.Header.Get("Content-Type") != "text/rot13" {
		t.Errorf("server saw %v host %q query %q body %q", got.Header, got.Host, got.URL.RawQuery, body)
	}
	// Decrypt gets the request as sent; checks see the plain body and the
	// server's own headers.
	if e.sent.Header.Get("X-Sig") != "POST uryyb" || !strings.HasSuffix(e.sent.URL, "sig=a%20b") || e.closed != 1 {
		t.Errorf("decrypt got %+v; closed %d", e.sent, e.closed)
	}
	want := "POST " + srv.URL + "/x?a=1&sig=a%20b\n" +
		"# encrypted by rot13: body, Content-Type, X-Key\n" +
		"# signed by sig: Host, X-Sig, ?sig\n"
	if !strings.HasPrefix(out.String(), want) || !strings.Contains(out.String(), "\n# body decrypted by rot13\n{\n  \"name\": \"Dune\"") {
		t.Errorf("output:\n%s\nwant it to start\n%s", out.String(), want)
	}
}

func TestRunSignErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	e := &rot13{failing: "nokey"}
	r := &Runner{Client: NewClient(0), Out: io.Discard, Encrypter: e, Signer: &headerSigner{}}
	for path, want := range map[string]string{
		"/nokey": "encrypt: no key",
		"/fail":  "signer: no key",
	} {
		es, _ := Parse("GET " + srv.URL + path + "\n")
		var err *Error
		if !errors.As(r.Run(context.Background(), es[0]), &err) || err.Code != ExitRuntime || err.Line != 1 || err.Msg != want {
			t.Errorf("%s: got %v, want %s", path, err, want)
		}
	}
	if e.closed != 1 {
		t.Errorf("closed %d times, want 1 (after the signer failed)", e.closed)
	}
}

func TestSignerSeesCookies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "abc"})
	}))
	defer srv.Close()
	es, err := Parse("GET " + srv.URL + "/login\n\nGET " + srv.URL + "/me\n")
	if err != nil {
		t.Fatal(err)
	}
	s := &headerSigner{}
	r := &Runner{Client: NewClient(0), Out: io.Discard, Signer: s}
	for _, e := range es {
		if err := r.Run(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.saw) != 2 || s.saw[0].Header.Get("Cookie") != "" || s.saw[1].Header.Get("Cookie") != "session=abc" {
		t.Errorf("signer saw %+v, want no cookie then session=abc", s.saw)
	}
}

// passThrough is an encrypter and signer that changes nothing, except to
// remove X-Mode and hide what it's told to.
type passThrough struct {
	secrets []string
	sent    Message
}

func (p *passThrough) Name() string { return "pass" }

func (p *passThrough) Encrypt(_ context.Context, line int, m Message) (*Encrypted, error) {
	return &Encrypted{
		Body:    m.Body, // the same body is no change
		Header:  http.Header{"Content-Type": m.Header["Content-Type"]},
		Remove:  []string{"x-mode"},
		Secrets: p.secrets,
		Close:   func() {},
		Decrypt: func(_ context.Context, req, resp Message) (*Decrypted, error) {
			p.sent = req
			return &Decrypted{Secrets: []string{"resp-secret", ""}}, nil
		},
	}, nil
}

func (p *passThrough) Sign(_ context.Context, line int, m Message) (*Signed, error) {
	return &Signed{Remove: []string{"X-Gone"}, Secrets: []string{"sign-secret"}}, nil
}

func TestRunPassThrough(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		io.WriteString(w, "plain")
	}))
	defer srv.Close()
	p := &passThrough{secrets: []string{"enc-secret"}}
	var out strings.Builder
	var secrets []string
	r := &Runner{Client: NewClient(0), Out: &out, Encrypter: p, Signer: p,
		OnSecret: func(s string) { secrets = append(secrets, s) }}
	run := func(src string) {
		t.Helper()
		out.Reset()
		es, err := Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Run(context.Background(), es[0]); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
	}

	// Nothing to change: no notes, and the request goes out as written.
	run("POST " + srv.URL + "\nContent-Type: text/plain\n`hello`\nHTTP 200\n[Asserts]\nbody == \"plain\"\n")
	if strings.Contains(out.String(), "#") {
		t.Errorf("notes for a request nothing changed:\n%s", out.String())
	}
	if got.Header.Get("Content-Type") != "text/plain" {
		t.Errorf("server saw %v", got.Header)
	}
	if strings.Join(secrets, ",") != "enc-secret,sign-secret,resp-secret" {
		t.Errorf("secrets %q", secrets)
	}

	// Removed headers aren't sent, and the notes say so; Decrypt sees the
	// request without them.
	run("GET " + srv.URL + "\nX-Mode: tamper\nX-Gone: 1\nX-Kept: 1\n")
	if got.Header.Get("X-Mode") != "" || got.Header.Get("X-Gone") != "" || got.Header.Get("X-Kept") != "1" {
		t.Errorf("server saw %v", got.Header)
	}
	if p.sent.Header.Get("X-Mode") != "" {
		t.Errorf("decrypt saw %v", p.sent.Header)
	}
	want := "# encrypted by pass: removed X-Mode\n# signed by pass: removed X-Gone\n"
	if !strings.Contains(out.String(), want) || strings.Contains(out.String(), "decrypted") {
		t.Errorf("output:\n%s\nwant\n%s", out.String(), want)
	}
}
