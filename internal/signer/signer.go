// Package signer runs the commands behind growl's -signer and -encrypt.
// Each call writes one JSON object to the command's stdin and reads one from
// its stdout. A request is
//
//	{"method": "POST", "url": "https://…",
//	 "headers": [["Content-Type", "application/json"], ["Host", "…"]],
//	 "body": "<base64>"}
//
// and a response {"status": 200, "headers": [[…]], "body": "<base64>"}.
// Headers are sorted by name and always include Host; bodies are always
// base64.
//
// The signer gets the request as it will be sent, after encryption, and
// answers {"headers": [[…]], "query": [[…]]}, both optional.
//
// The encrypter runs as "cmd request" before signing (the word goes after
// the command, as git passes a file to its editor command), getting the
// request and answering {"body": "<base64>", "headers": [[…]]}; then as
// "cmd response", getting {"request": …as sent…, "response": …} and
// answering {"body": "<base64>"}. All fields are optional: without a body,
// the body stays as it is. "text" gives a body as plain text instead of
// "body". Both calls share GROWL_STATE, a private directory removed once
// the response is handled.
//
// Headers a command returns are set, replacing any of the same name;
// Content-Length can't be set. Query parameters are appended. Unknown fields
// are an error. Every call gets GROWL_FILE and GROWL_LINE; its stderr is
// passed on, and a non-zero exit fails the request.
package signer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/synthlike/growl/internal/hurl"
)

// Command is a hurl.Signer and hurl.Encrypter that runs a shell command.
type Command struct {
	Cmd    string    // run with sh -c, with any argument after it
	File   string    // the .hurl file's name, in GROWL_FILE
	Stderr io.Writer // gets the command's stderr
}

var (
	_ hurl.Signer    = (*Command)(nil)
	_ hurl.Encrypter = (*Command)(nil)
)

func (c *Command) Name() string { return c.Cmd }

type message struct {
	Method  string     `json:"method,omitempty"`
	URL     string     `json:"url,omitempty"`
	Status  int        `json:"status,omitempty"`
	Headers [][]string `json:"headers"`
	Body    []byte     `json:"body"` // base64, by encoding/json
}

func toWire(m hurl.Message) message {
	w := message{Method: m.Method, URL: m.URL, Status: m.Status, Headers: [][]string{}, Body: m.Body}
	for _, k := range slices.Sorted(maps.Keys(m.Header)) {
		for _, v := range m.Header[k] {
			w.Headers = append(w.Headers, []string{k, v})
		}
	}
	if w.Body == nil {
		w.Body = []byte{} // "", not null
	}
	return w
}

// headers turns returned [name, value] pairs into headers to set.
func headers(pairs [][]string) (http.Header, error) {
	h := http.Header{}
	for _, p := range pairs {
		if len(p) != 2 || p[0] == "" {
			return nil, fmt.Errorf("want each header as [name, value], got %q", p)
		}
		h.Add(p[0], p[1])
	}
	if _, ok := h["Content-Length"]; ok {
		return nil, errors.New("Content-Length can't be set")
	}
	if len(h["Host"]) > 1 {
		return nil, errors.New("Host can be set once")
	}
	return h, nil
}

// body is the body in an answer: nil without one.
type body struct {
	Body *[]byte `json:"body"` // base64, by encoding/json
	Text *string `json:"text"`
}

func (b body) check() ([]byte, error) {
	switch {
	case b.Body != nil && b.Text != nil:
		return nil, errors.New(`want "body" or "text", not both`)
	case b.Body != nil:
		return append([]byte{}, *b.Body...), nil
	case b.Text != nil:
		return append([]byte{}, *b.Text...), nil
	}
	return nil, nil
}

func (c *Command) Sign(ctx context.Context, line int, req hurl.Message) (*hurl.Signed, error) {
	var out struct {
		Headers [][]string `json:"headers"`
		Query   [][]string `json:"query"`
	}
	if err := c.call(ctx, nil, line, "", toWire(req), &out); err != nil {
		return nil, err
	}
	h, err := headers(out.Headers)
	if err != nil {
		return nil, err
	}
	s := &hurl.Signed{Header: h}
	for _, p := range out.Query {
		if len(p) != 2 || p[0] == "" {
			return nil, fmt.Errorf("want each query parameter as [name, value], got %q", p)
		}
		s.Query = append(s.Query, [2]string{p[0], p[1]})
	}
	return s, nil
}

func (c *Command) Encrypt(ctx context.Context, line int, req hurl.Message) (*hurl.Encrypted, error) {
	state, err := os.MkdirTemp("", "growl-state-")
	if err != nil {
		return nil, err
	}
	closeState := func() { os.RemoveAll(state) }
	var out struct {
		Headers [][]string `json:"headers"`
		body
	}
	if err := c.call(ctx, []string{"request"}, line, state, toWire(req), &out); err != nil {
		closeState()
		return nil, err
	}
	h, err := headers(out.Headers)
	var b []byte
	if err == nil {
		b, err = out.body.check()
	}
	if err != nil {
		closeState()
		return nil, fmt.Errorf("request: %w", err)
	}
	return &hurl.Encrypted{
		Body:   b,
		Header: h,
		Close:  closeState,
		Decrypt: func(ctx context.Context, req, resp hurl.Message) (*hurl.Decrypted, error) {
			var out body
			in := struct {
				Request  message `json:"request"`
				Response message `json:"response"`
			}{toWire(req), toWire(resp)}
			if err := c.call(ctx, []string{"response"}, line, state, in, &out); err != nil {
				return nil, err
			}
			b, err := out.check()
			if err != nil {
				return nil, fmt.Errorf("response: %w", err)
			}
			return &hurl.Decrypted{Body: b}, nil
		},
	}, nil
}

// call runs the command with args, in as its stdin, and reads its stdout
// into out, strictly.
func (c *Command) call(ctx context.Context, args []string, line int, state string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", c.Cmd + ` "$@"`, "sh"}, args...)...)
	cmd.Env = append(os.Environ(), "GROWL_FILE="+c.File, "GROWL_LINE="+strconv.Itoa(line))
	if state != "" {
		cmd.Env = append(cmd.Env, "GROWL_STATE="+state)
	}
	cmd.Stdin = bytes.NewReader(b)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	phase := strings.Join(args, " ")
	if phase != "" {
		phase += ": "
	}
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%s%v: %s", phase, err, msg)
		}
		return fmt.Errorf("%s%v", phase, err)
	}
	if c.Stderr != nil && stderr.Len() > 0 {
		c.Stderr.Write(stderr.Bytes())
	}
	dec := json.NewDecoder(&stdout)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%sreading its output: %v", phase, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%sreading its output: more after the JSON object", phase)
	}
	return nil
}
