package hurl

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Runner sends entries and checks their responses. Values captured by one
// entry, and cookies its response sets, are available to the entries it
// runs after it.
type Runner struct {
	Client  *http.Client // should not follow redirects, like hurl
	Lookup  Lookup       // environment variables, after Vars
	Out     io.Writer
	Headers bool // print response headers

	// Vars holds variables from --variable and --variables-file, as
	// ParseVariable and ParseVariables return them. They win over Lookup.
	Vars map[string]any

	// CapturedAt maps names captured by entries that won't run to the
	// line of the entry, for the undefined-variable hint.
	CapturedAt map[string]int
	// OnSecret receives each value captured with redact, before it can be
	// printed, so output can hide it.
	OnSecret func(string)
	// Encrypter, if set, replaces each request's body, then its response's.
	Encrypter Encrypter
	// Signer, if set, adds headers and query parameters to each request,
	// after it's encrypted.
	Signer Signer

	captures  map[string]any
	jar       *cookiejar.Jar
	notes     []string // what the encrypter and signer did to this request
	decrypted bool     // whether the encrypter changed its response's body
}

// NewClient returns a client that, like hurl by default, doesn't follow
// redirects. A zero timeout means none.
func NewClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// value finds a template variable as hurl does: a capture first, then
// Vars, then the environment.
func (r *Runner) value(name string) (any, bool) {
	if v, ok := r.captures[name]; ok {
		return v, true
	}
	if v, ok := r.Vars[name]; ok {
		return v, true
	}
	if s, ok := r.Lookup(name); ok {
		return fromEnv(s), true
	}
	return nil, false
}

func (r *Runner) hint(name string) string {
	if line, ok := r.CapturedAt[name]; ok {
		return fmt.Sprintf("captured by the request at line %d; run up to here with -to", line)
	}
	return fmt.Sprintf("pass --variable %[1]s=… or set GROWL_VARIABLE_%[1]s, HURL_VARIABLE_%[1]s or %[1]s", name)
}

// Run sends e, prints the response, takes its captures and checks it.
func (r *Runner) Run(ctx context.Context, e Entry) error {
	req, err := r.request(ctx, e)
	if err != nil {
		return err
	}
	r.addCookies(req)
	r.notes, r.decrypted = nil, false
	var enc *Encrypted
	if r.Encrypter != nil {
		if enc, err = r.encrypt(ctx, e.Line, req); err != nil {
			return err
		}
		defer enc.Close()
	}
	if r.Signer != nil {
		if err := r.sign(ctx, e.Line, req); err != nil {
			return err
		}
	}
	var sent Message
	if enc != nil {
		if sent, err = message(req); err != nil {
			return err
		}
	}
	fmt.Fprintf(r.Out, "%s %s\n", req.Method, req.URL)
	for _, n := range r.notes {
		fmt.Fprintln(r.Out, n)
	}
	start := time.Now()
	hr, err := r.Client.Do(req)
	if err != nil {
		return &Error{Line: e.Line, Msg: err.Error(), Code: ExitRuntime}
	}
	defer hr.Body.Close()
	r.jar.SetCookies(req.URL, hr.Cookies())
	data, err := io.ReadAll(hr.Body)
	if err != nil {
		return &Error{Line: e.Line, Msg: "reading the response: " + err.Error(), Code: ExitRuntime}
	}
	dur := time.Since(start)
	if enc != nil {
		got := Message{Status: hr.StatusCode, Header: hr.Header.Clone(), Body: data}
		if data, err = r.decrypt(ctx, e.Line, enc, sent, got); err != nil {
			return err
		}
	}
	resp := &response{Response: hr, data: data, dur: dur}

	// Captures come first: redacted values must be hidden before the body
	// is printed, and asserts may use them.
	var captured map[string]any
	var capErr error
	if e.Response != nil {
		captured, capErr = r.capture(e.Response.Captures, resp)
	}

	fmt.Fprintf(r.Out, "%s %s  %s\n", hr.Proto, hr.Status, resp.dur.Round(time.Millisecond))
	if r.decrypted {
		fmt.Fprintf(r.Out, "# body decrypted by %s\n", r.Encrypter.Name())
	}
	if r.Headers {
		for _, k := range slices.Sorted(maps.Keys(hr.Header)) {
			for _, v := range hr.Header[k] {
				fmt.Fprintf(r.Out, "%s: %s\n", k, v)
			}
		}
	}
	printBody(r.Out, hr.Header.Get("Content-Type"), data)
	if e.Response == nil {
		return nil
	}
	if err := r.implicit(e.Response, hr); err != nil {
		return err
	}
	if capErr != nil {
		return capErr
	}
	if r.captures == nil {
		r.captures = map[string]any{}
	}
	maps.Copy(r.captures, captured)
	return r.asserts(e.Response.Asserts, resp)
}

func (r *Runner) request(ctx context.Context, e Entry) (*http.Request, error) {
	u, err := expand(e.URL, e.Line, r)
	if err != nil {
		return nil, err
	}
	if len(e.Query) > 0 {
		pu, err := url.Parse(u)
		if err != nil {
			return nil, &Error{Line: e.Line, Msg: err.Error(), Code: ExitRuntime}
		}
		// Appended to the URL's own query, as hurl does.
		q, err := r.encode(e.Query)
		if err != nil {
			return nil, err
		}
		if pu.RawQuery != "" {
			q = pu.RawQuery + "&" + q
		}
		pu.RawQuery = q
		u = pu.String()
	}
	var body io.Reader
	if e.Body != nil {
		text := e.Body.Text
		if !e.Body.XML { // hurl sends XML as written, {{templates}} included
			if text, err = expand(text, e.Body.Line, r); err != nil {
				return nil, err
			}
		}
		body = strings.NewReader(text)
	}
	if len(e.Form) > 0 {
		form, err := r.encode(e.Form)
		if err != nil {
			return nil, err
		}
		body = strings.NewReader(form)
	}
	req, err := http.NewRequestWithContext(ctx, e.Method, u, body)
	if err != nil {
		return nil, &Error{Line: e.Line, Msg: err.Error(), Code: ExitRuntime}
	}
	for _, h := range e.Headers {
		v, err := expand(h.Value, h.Line, r)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(h.Name, "Host") {
			req.Host = v
			continue
		}
		req.Header.Add(h.Name, v)
	}
	if e.Auth != nil {
		user, pass, err := r.expandPair(*e.Auth)
		if err != nil {
			return nil, err
		}
		// Added after any Authorization header, not replacing it: hurl sends both.
		req.Header.Add("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))
	}
	if req.Header.Get("Content-Type") == "" {
		switch {
		case e.Body != nil && e.Body.JSON:
			req.Header.Set("Content-Type", "application/json")
		case e.Body != nil && e.Body.XML:
			req.Header.Set("Content-Type", "application/xml")
		case len(e.Form) > 0:
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	return req, nil
}

// addCookies puts the cookies earlier responses set for req's URL in a
// Cookie header of their own, before any the file gives: as hurl sends them.
// They're added here rather than by the client so a Signer sees them.
func (r *Runner) addCookies(req *http.Request) {
	if r.jar == nil {
		r.jar, _ = cookiejar.New(nil)
	}
	var cs []string
	for _, c := range r.jar.Cookies(req.URL) {
		cs = append(cs, c.String())
	}
	if len(cs) > 0 {
		req.Header["Cookie"] = append([]string{strings.Join(cs, "; ")}, req.Header["Cookie"]...)
	}
}

// expandPair fills the templates in a pair's name and value.
func (r *Runner) expandPair(p Pair) (name, value string, err error) {
	if name, err = expand(p.Name, p.Line, r); err != nil {
		return "", "", err
	}
	value, err = expand(p.Value, p.Line, r)
	return name, value, err
}

// encode expands pairs and joins them as k=v&k=v, in order, with spaces as
// %20: as hurl sends queries and forms.
func (r *Runner) encode(ps []Pair) (string, error) {
	kv := make([]string, len(ps))
	for i, p := range ps {
		k, v, err := r.expandPair(p)
		if err != nil {
			return "", err
		}
		kv[i] = queryEscape(k) + "=" + queryEscape(v)
	}
	return strings.Join(kv, "&"), nil
}

// printBody writes JSON indented, text as is and binary as a size.
func printBody(w io.Writer, ctype string, data []byte) {
	if len(data) == 0 {
		return
	}
	var buf bytes.Buffer
	if json.Indent(&buf, data, "", "  ") == nil {
		buf.WriteByte('\n')
		w.Write(buf.Bytes())
		return
	}
	if !utf8.Valid(data) {
		fmt.Fprintf(w, "<%d bytes of %s>\n", len(data), cmp.Or(ctype, "binary data"))
		return
	}
	w.Write(data)
	if data[len(data)-1] != '\n' {
		io.WriteString(w, "\n")
	}
}

// response is a received response that queries read from.
type response struct {
	*http.Response
	data    []byte
	dur     time.Duration
	doc     any
	docErr  error
	decoded bool
}

// query returns what q selects, none{} for nothing, or a reason it can't,
// for the assert or capture at line. err is a template error in a filter.
func (x *response) query(q Query, line int, sc scope) (got any, why string, err error) {
	got = none{}
	switch q.Kind {
	case "status":
		got = json.Number(strconv.Itoa(x.StatusCode))
	case "duration":
		got = json.Number(strconv.FormatInt(x.dur.Milliseconds(), 10))
	case "body", "regex":
		got = string(x.data)
	case "header": // several values make a list, as in hurl
		switch vs := x.Header.Values(q.Arg); len(vs) {
		case 0:
		case 1:
			got = vs[0]
		default:
			l := make([]any, len(vs))
			for i, v := range vs {
				l[i] = v
			}
			got = l
		}
	case "jsonpath":
		if !x.decoded {
			x.doc, x.docErr = decodeJSON(x.data)
			x.decoded = true
		}
		if x.docErr != nil {
			return nil, "the body is not JSON: " + x.docErr.Error(), nil
		}
		// Selecting nothing is none, even for a wildcard, as in hurl.
		switch nodes := q.Path.eval(x.doc); {
		case len(nodes) == 0:
		case q.Path.definite:
			got = nodes[0]
		default:
			got = nodes
		}
	}
	for _, f := range q.Filters {
		if got, why, err = f.apply(got, line, sc); why != "" || err != nil {
			return nil, why, err
		}
	}
	return got, "", nil
}

// capture evaluates an entry's captures against its response.
func (r *Runner) capture(cs []Capture, resp *response) (map[string]any, error) {
	out := map[string]any{}
	for _, c := range cs {
		v, why, err := resp.query(c.Query, c.Line, r)
		if err != nil {
			return nil, err
		}
		if why == "" {
			if _, ok := v.(none); ok {
				why = "selects nothing"
			}
		}
		if why != "" {
			return nil, &Error{Line: c.Line, Msg: c.Text + ": " + why, Code: ExitRuntime}
		}
		if c.Redact && r.OnSecret != nil {
			if s, err := render(v); err == nil && s != "" {
				r.OnSecret(s)
			}
		}
		out[c.Name] = v
	}
	return out, nil
}

// implicit checks the HTTP line: version, status and header lines,
// reporting every failure.
func (r *Runner) implicit(want *Response, resp *http.Response) error {
	var errs []error
	fail := func(line int, format string, args ...any) {
		errs = append(errs, &Error{Line: line, Msg: fmt.Sprintf(format, args...), Code: ExitAssert})
	}
	if want.Version != "" {
		got := strings.TrimSuffix(strings.TrimPrefix(resp.Proto, "HTTP/"), ".0")
		if want.Version == "1.0" && got == "1" {
			got = "1.0"
		}
		if got != want.Version {
			fail(want.Line, "HTTP/%s: got %s", want.Version, resp.Proto)
		}
	}
	if want.Status != 0 && resp.StatusCode != want.Status {
		fail(want.Line, "HTTP %d: got %d", want.Status, resp.StatusCode)
	}
	for _, h := range want.Headers {
		v, err := expand(h.Value, h.Line, r)
		if err != nil {
			return err
		}
		got := resp.Header.Values(h.Name)
		if !slices.Contains(got, v) {
			if len(got) == 0 {
				fail(h.Line, "header %s: want %q, got none", h.Name, v)
			} else {
				fail(h.Line, "header %s: want %q, got %q", h.Name, v, strings.Join(got, ", "))
			}
		}
	}
	return errors.Join(errs...)
}

// asserts checks [Asserts], reporting every failure.
func (r *Runner) asserts(as []Assert, resp *response) error {
	var errs []error
	for _, a := range as {
		var w any
		if a.Want != nil {
			var err error
			if w, err = a.want(r); err != nil {
				return err
			}
		}
		got, why, err := resp.query(a.Query, a.Line, r)
		if err != nil {
			return err
		}
		switch {
		case why != "":
			errs = append(errs, &Error{Line: a.Line, Msg: a.Text + ": " + why, Code: ExitAssert})
		case !a.check(got, w):
			errs = append(errs, &Error{Line: a.Line, Msg: a.Text + ": got " + show(got), Code: ExitAssert})
		}
	}
	return errors.Join(errs...)
}

// decodeJSON decodes a whole body, keeping numbers exact.
func decodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("data after the JSON value")
	}
	return v, nil
}

// queryEscape escapes a query key or value with spaces as %20.
func queryEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
