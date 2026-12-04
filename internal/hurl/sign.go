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
	Header  http.Header // set, replacing headers of the same name
	Remove  []string    // names of headers to remove
	Query   [][2]string // appended to the URL's query, in order
	Secrets []string    // values to hide in output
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
	Body    []byte      // the body to send; nil leaves it as it is
	Header  http.Header // set, replacing headers of the same name
	Remove  []string    // names of headers to remove
	Secrets []string    // values to hide in output
	// Decrypt returns the response's body, given the request as sent.
	Decrypt func(ctx context.Context, req, resp Message) (*Decrypted, error)
	// Close releases what Encrypt and Decrypt share.
	Close func()
}

// Decrypted is a response's decrypted body.
type Decrypted struct {
	Body    []byte   // the body to print and check; nil leaves it as it is
	Secrets []string // values to hide in output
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

// edit sets each header in h on req, replacing any of the same name, then
// removes those named in remove. It returns the names of headers whose
// values it changed and of those it removed, for the note.
func edit(req *http.Request, h http.Header, remove []string) (changed, removed []string) {
	for _, k := range slices.Sorted(maps.Keys(h)) {
		if k == "Host" {
			if h.Get(k) != cmp.Or(req.Host, req.URL.Host) {
				changed = append(changed, k)
			}
			req.Host = h.Get(k)
			continue
		}
		if !slices.Equal(req.Header[k], h[k]) {
			changed = append(changed, k)
		}
		req.Header[k] = h[k]
	}
	for _, k := range remove {
		k = http.CanonicalHeaderKey(k)
		if _, ok := req.Header[k]; ok {
			removed = append(removed, k)
			delete(req.Header, k)
		}
	}
	return changed, removed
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
	r.secret(enc.Secrets)
	var changed []string
	if enc.Body != nil && !bytes.Equal(enc.Body, m.Body) {
		setBody(req, enc.Body)
		changed = append(changed, "body")
	}
	headers, removed := edit(req, enc.Header, enc.Remove)
	r.note("encrypted by", r.Encrypter.Name(), append(changed, headers...), removed)
	return enc, nil
}

// decrypt returns the response's body as r.Encrypter decrypts it.
func (r *Runner) decrypt(ctx context.Context, line int, enc *Encrypted, sent, got Message) ([]byte, error) {
	d, err := enc.Decrypt(ctx, sent, got)
	if err != nil {
		return nil, &Error{Line: line, Msg: "decrypt: " + err.Error(), Code: ExitRuntime}
	}
	r.secret(d.Secrets)
	if d.Body == nil || bytes.Equal(d.Body, got.Body) {
		return got.Body, nil
	}
	r.decrypted = true
	return d.Body, nil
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
	r.secret(s.Secrets)
	changed, removed := edit(req, s.Header, s.Remove)
	if len(s.Query) > 0 {
		q := []string{}
		if req.URL.RawQuery != "" {
			q = append(q, req.URL.RawQuery)
		}
		for _, p := range s.Query {
			q = append(q, queryEscape(p[0])+"="+queryEscape(p[1]))
			changed = append(changed, "?"+p[0])
		}
		req.URL.RawQuery = strings.Join(q, "&")
	}
	r.note("signed by", r.Signer.Name(), changed, removed)
	return nil
}

// secret hands values a signer or encrypter wants hidden to OnSecret.
func (r *Runner) secret(vs []string) {
	for _, v := range vs {
		if v != "" && r.OnSecret != nil {
			r.OnSecret(v)
		}
	}
}

// note queues a line saying what a signer or encrypter changed, printed
// with the request line, as in "# signed by cmd: X-Sig; removed X-Mode".
// When nothing changed, nothing is said.
func (r *Runner) note(did, name string, changed, removed []string) {
	var parts []string
	if len(changed) > 0 {
		parts = append(parts, strings.Join(changed, ", "))
	}
	if len(removed) > 0 {
		parts = append(parts, "removed "+strings.Join(removed, ", "))
	}
	if len(parts) > 0 {
		r.notes = append(r.notes, fmt.Sprintf("# %s %s: %s", did, name, strings.Join(parts, "; ")))
	}
}
