package hurl

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// Message is a request or a response as a Signer or Encrypter sees it.
// Requests have Method and URL, and a Host header for their Host; responses
// have Status.
type Message struct {
	Method string
	URL    string
	Status int
	Header http.Header
	Body   []byte
}

// Signer adds headers and query parameters to each request, after it's
// encrypted and before it's sent. It can't change the body. Signing is
// growl's own: hurl has no such hook.
type Signer interface {
	Name() string
	Sign(ctx context.Context, line int, req Message) (*Signed, error)
}

// Signed is what a Signer adds to a request.
type Signed struct {
	Header http.Header // set, replacing headers of the same name
	Query  [][2]string // appended to the URL's query, in order
}

// Encrypter replaces each request's body before it's signed, and its
// response's body before that's printed and checked. It can't change the
// method, URL or the response's status and headers.
type Encrypter interface {
	Name() string
	Encrypt(ctx context.Context, line int, req Message) (*Encrypted, error)
}

// Encrypted is an encrypted request body, and how to decrypt the response.
type Encrypted struct {
	Body   []byte
	Header http.Header // set, replacing headers of the same name
	// Decrypt returns the response's body, given the request as sent.
	Decrypt func(ctx context.Context, req, resp Message) ([]byte, error)
	// Close releases what Encrypt and Decrypt share.
	Close func()
}

// message reads req into a Message, leaving req able to send its body.
func message(req *http.Request) (Message, error) {
	m := Message{Method: req.Method, URL: req.URL.String(), Header: req.Header.Clone(), Body: []byte{}}
	m.Header.Set("Host", cmp.Or(req.Host, req.URL.Host))
	if req.Body != nil && req.Body != http.NoBody {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return m, err
		}
		m.Body = b
		setBody(req, b)
	}
	return m, nil
}

func setBody(req *http.Request, b []byte) {
	req.ContentLength = int64(len(b))
	if len(b) == 0 {
		req.Body, req.GetBody = http.NoBody, nil
		return
	}
	req.Body = io.NopCloser(bytes.NewReader(b))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
}

// setHeaders sets each header in h on req, replacing any of the same name,
// and returns their names.
func setHeaders(req *http.Request, h http.Header) []string {
	names := slices.Sorted(maps.Keys(h))
	for _, k := range names {
		if k == "Host" {
			req.Host = h.Get(k)
			continue
		}
		req.Header[k] = h[k]
	}
	return names
}

// encrypt replaces req's body with r.Encrypter's, and returns what decrypts
// the response.
func (r *Runner) encrypt(ctx context.Context, line int, req *http.Request) (*Encrypted, error) {
	m, err := message(req)
	if err != nil {
		return nil, err
	}
	enc, err := r.Encrypter.Encrypt(ctx, line, m)
	if err != nil {
		return nil, &Error{Line: line, Msg: "encrypt: " + err.Error(), Code: ExitRuntime}
	}
	setBody(req, enc.Body)
	names := setHeaders(req, enc.Header)
	r.note("encrypted by %s: %s", r.Encrypter.Name(), strings.Join(append([]string{"body"}, names...), ", "))
	return enc, nil
}

// sign adds r.Signer's headers and query parameters to req.
func (r *Runner) sign(ctx context.Context, line int, req *http.Request) error {
	m, err := message(req)
	if err != nil {
		return err
	}
	s, err := r.Signer.Sign(ctx, line, m)
	if err != nil {
		return &Error{Line: line, Msg: "signer: " + err.Error(), Code: ExitRuntime}
	}
	names := setHeaders(req, s.Header)
	if len(s.Query) > 0 {
		q := []string{}
		if req.URL.RawQuery != "" {
			q = append(q, req.URL.RawQuery)
		}
		for _, p := range s.Query {
			q = append(q, queryEscape(p[0])+"="+queryEscape(p[1]))
			names = append(names, "?"+p[0])
		}
		req.URL.RawQuery = strings.Join(q, "&")
	}
	r.note("signed by %s: %s", r.Signer.Name(), strings.Join(names, ", "))
	return nil
}

// note queues a line saying what a signer or encrypter did, printed with
// the request line.
func (r *Runner) note(format string, args ...any) {
	r.notes = append(r.notes, "# "+fmt.Sprintf(format, args...))
}
