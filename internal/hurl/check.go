package hurl

import "errors"

// Check reports each variable in es's {{templates}} that wouldn't be
// defined when they run in order, once, where it's first used, with the
// error running them would give. It sends nothing. A name is defined by Vars, Lookup or a capture of an earlier
// entry; an entry's own captures count for its asserts, as when it runs.
// Check assumes every entry succeeds, so their captures are all there.
func (r *Runner) Check(es []Entry) error {
	c := &checker{r: r, captured: map[string]bool{}, reported: map[string]bool{}}
	for _, e := range es {
		c.entry(e)
	}
	return errors.Join(c.errs...)
}

// checker is a scope in which every variable that would be defined has an
// empty value, collecting the errors of templates that wouldn't be.
type checker struct {
	r        *Runner
	captured map[string]bool
	reported map[string]bool // undefined, and already in errs
	errs     []error
}

func (c *checker) value(name string) (any, bool) {
	if c.captured[name] || c.reported[name] {
		return "", true
	}
	if _, ok := c.r.Vars[name]; ok {
		return "", true
	}
	if c.r.Lookup != nil {
		if _, ok := c.r.Lookup(name); ok {
			return "", true
		}
	}
	c.reported[name] = true
	return nil, false
}

func (c *checker) hint(name string) string { return c.r.hint(name) }

func (c *checker) expand(s string, line int) {
	if _, err := expand(s, line, c); err != nil {
		c.errs = append(c.errs, err)
	}
}

func (c *checker) pairs(ps []Pair) {
	for _, p := range ps {
		c.expand(p.Name, p.Line)
		c.expand(p.Value, p.Line)
	}
}

func (c *checker) filters(fs []Filter, line int) {
	for _, f := range fs {
		if f.Pattern != nil && f.Pattern.Re == nil {
			c.expand(f.Pattern.Text, line)
		}
	}
}

// entry checks e in the order Run fills its templates.
func (c *checker) entry(e Entry) {
	c.expand(e.URL, e.Line)
	c.pairs(e.Query)
	if e.Body != nil && !e.Body.XML {
		c.expand(e.Body.Text, e.Body.Line)
	}
	c.pairs(e.Form)
	for _, h := range e.Headers {
		c.expand(h.Value, h.Line)
	}
	if e.Auth != nil {
		c.pairs([]Pair{*e.Auth})
	}
	resp := e.Response
	if resp == nil {
		return
	}
	// Captures and implicit header asserts see only earlier captures.
	for _, cp := range resp.Captures {
		c.filters(cp.Filters, cp.Line)
	}
	for _, h := range resp.Headers {
		c.expand(h.Value, h.Line)
	}
	for _, cp := range resp.Captures {
		c.captured[cp.Name] = true
	}
	for _, a := range resp.Asserts {
		c.filters(a.Filters, a.Line)
		if a.Want != nil && (a.Want.Kind == 's' || a.Want.Kind == 't') {
			c.expand(a.Want.Text, a.Line)
		}
	}
}
