# growl

Plain-text HTTP requests you can read, run and check.

Saved `curl` commands tend to end up inside shell scripts, with parameters
passed as arguments, quoting to untangle and `jq` piped on the end. By then you
can't tell what's actually being sent. growl files are the request: method,
URL, headers and body, then what the response should look like.

growl understands a subset of [Hurl](https://hurl.dev)'s format, focused on
HTTP and JSON. It's built to run one request at a time from your editor, and
whole files in CI. Files growl accepts also run unchanged under real hurl.

## A first request

Save this as `octocat.hurl`:

```hurl
GET https://api.github.com/users/octocat
HTTP 200
[Asserts]
jsonpath "$.login" == "octocat"
jsonpath "$.type" == "User"
jsonpath "$.public_repos" > 0
```

The first line is the request. Everything after it describes the response
you expect:

- `HTTP 200`: the status must be 200.
- `jsonpath "$.login" == "octocat"`: the JSON body's `login` field must be
  `"octocat"`. `$` is the whole body, and `.login` is a field in it.
- `jsonpath "$.type" == "User"`: it's a user, not an organization.
- `jsonpath "$.public_repos" > 0`: the user has at least one public repo.

Run it:

```console
$ growl octocat.hurl
GET https://api.github.com/users/octocat
HTTP/2.0 200 OK  417ms
{
  "login": "octocat",
  ...
  "type": "User",
  ...
  "public_repos": 8,
  ...
}
```

growl prints the request, the status with its timing, and the body, with JSON
indented. All the checks passed, so growl exits 0.

## Chaining requests

A request can capture values from its response for the ones after it. This
`repo.hurl` finds a repository's owner, then looks the owner up:

```hurl
GET https://api.github.com/repos/golang/go
HTTP 200
[Captures]
owner: jsonpath "$.owner.login"
[Asserts]
jsonpath "$.name" == "go"
jsonpath "$.archived" == false
jsonpath "$.topics" count > 0

GET https://api.github.com/users/{{owner}}
HTTP 200
[Asserts]
jsonpath "$.type" == "Organization"
```

`owner: jsonpath "$.owner.login"` saves the owner's name as `owner`, and the
second request uses it as `{{owner}}`. `count` checks how many items a list
has: here, that the repository has at least one topic.

When a check fails, growl prints the file, line, check and the value it got
instead, then exits 4. Every failing check of a request is reported, not just
the first. Change lines 7 and 8 to expect `true` and `> 100`, and:

```console
$ growl repo.hurl
...
repo.hurl:7: jsonpath "$.archived" == true: got false
repo.hurl:8: jsonpath "$.topics" count > 100: got 4
```

Editors that jump to `file:line` take you straight to the check.

## Running part of a file

```sh
growl api.hurl              # every request, in order
growl -line 12 api.hurl     # only the request around line 12
growl -to 12 api.hurl       # every request up to and including that one
```

`-line` is what an editor binds to a key: put the cursor on a request and run
it alone. A request that needs an earlier capture says so:

```console
$ growl -line 10 repo.hurl
repo.hurl:10: undefined variable owner (captured by the request at line 1; run up to here with -to)
```

Cookies work the same way: a request run alone has none from earlier
responses, so run a login request with `-to`.

`-check` sends nothing. It parses the file and reports each variable that
wouldn't be defined, once, where it's first used, then exits 0, 2 for a
parse error or 3 for an undefined variable. Captures count as defined for
the requests after them. Run it in CI, or after upgrading growl:

```sh
growl -check -variables-file staging.env api.hurl
```

| Flag | What it does |
| --- | --- |
| `-line n` | Run only the request around line `n` |
| `-to n` | Run the requests up to and including the one around line `n` |
| `-variable name=value` | Define a variable; repeat for more |
| `-variables-file file` | Read `name=value` lines from a file; repeat for more |
| `-stdin` | Read the file's text from stdin; the argument only names it (for unsaved editor buffers) |
| `-check` | Parse the file and check its variables, without sending anything |
| `-i` | Also print response headers |
| `-timeout d` | Give up on a request after `d`, such as `30s` (default: never) |
| `-signer cmd` | Add headers or query parameters to each request with a command; default `$GROWL_SIGNER` |
| `-encrypt cmd` | Encrypt each request's body, and decrypt its response's, with a command; default `$GROWL_ENCRYPT` |
| `-version` | Print growl's version |

## Variables and secrets

`{{name}}` fills in a variable. Variables come from the command line, from a
variables file, or from the environment:

```hurl
GET {{API_URL}}/me
Authorization: Bearer {{API_TOKEN}}
HTTP 200
```

```sh
growl -variable API_URL=http://localhost:8080 me.hurl
growl -variables-file staging.env me.hurl
API_URL=http://localhost:8080 growl me.hurl
```

A variables file holds one `name=value` per line. Blank lines and lines
starting with `#` are skipped:

```sh
# staging.env
API_URL=https://staging.example.com
ORDER_ID="1042"
```

An unquoted value takes the type it looks like, so `7` equals the number 7
in a check. In double quotes it stays a string. When a name is defined in
several places, a capture wins, then `-variable`, then the variables files
(the last one first), then the environment: `GROWL_VARIABLE_name`,
`HURL_VARIABLE_name`, then plain `name`. Commands work the same way with
real hurl, which takes the same flags.

Keep secrets out of variables files. Pass them through the environment
instead, where your shell, CI or a password manager can provide them.

A variable that isn't set is an error, never an empty string. `{{newUuid}}`
and `{{newDate}}` are built in, for request IDs and idempotency keys.

growl prints secrets as `***`: the values of environment variables whose
names look secret (`*TOKEN*`, `*SECRET*`, `*PASSW*`, `*API_KEY*`…), and
values captured with `redact`:

```hurl
POST {{API_URL}}/login
{"user": "{{API_USER}}", "password": "{{API_PASSWORD}}"}
HTTP 200
[Captures]
session: jsonpath "$.token" redact
```

## Logging in and getting tokens

`[BasicAuth]` sends a user and password, and `[FormParams]` sends a form.
Together they make an OAuth client-credentials token request:

```hurl
POST {{AUTH_URL}}/oauth/token
[BasicAuth]
{{CLIENT_ID}}: {{CLIENT_SECRET}}
[FormParams]
grant_type: client_credentials
scope: orders:read
HTTP 200
[Captures]
token: jsonpath "$.access_token" redact

GET {{API_URL}}/orders
Authorization: Bearer {{token}}
HTTP 200
```

The form goes out as `application/x-www-form-urlencoded`, unless you set
a Content-Type. A request with `[FormParams]` can't also have a body.
`[BasicAuth]` adds to an `Authorization` header you write, rather than
replacing it, as in hurl.

Cookies carry over too. Cookies a response sets go with the later requests
of the same run that match their domain and path, until they expire, so a
form login works without capturing anything:

```hurl
POST {{API_URL}}/login
[FormParams]
user: {{USER}}
password: {{PASSWORD}}
HTTP 302

GET {{API_URL}}/account
HTTP 200
```

Each run starts with no cookies, and none are saved afterwards. A
`Cookie:` header you write is sent alongside them, as in hurl.

When an ID comes back in a header rather than the body, `regex` picks it
out. It takes the first group in parentheses, as a string:

```hurl
POST {{API_URL}}/orders
{"sku": "demo-widget"}
HTTP 201
[Captures]
order: header "Location" regex "/orders/(\\d+)"

GET {{API_URL}}/orders/{{order}}
HTTP 200
```

The pattern is a `"string"`, where `\\` stands for one backslash, or a
`/regex/`, where it doesn't: `regex /\/orders\/(\d+)/`. On its own,
`regex` reads the body. Without a match, or without a group, it selects
nothing.

## Signing and encrypting requests

Many APIs want each request signed (HMAC or RSA over the method, path,
timestamp and body), and some want the body encrypted (AES, with the key
wrapped in RSA). Each API defines its own scheme, so growl doesn't build
any in. Commands you supply do the work, and growl says what they did:

```console
$ HMAC_SECRET=… growl -signer examples/signers/hmac-sha256.sh api.hurl
POST https://api.example.com/orders?dry=true
# signed by examples/signers/hmac-sha256.sh: X-Signature, X-Timestamp
HTTP/2.0 200 OK  212ms
...
```

Each command reads one JSON object on stdin and writes one on stdout. A
request looks like this; headers are sorted by name and always include
`Host`, and the body is always base64:

```json
{"method": "POST",
 "url": "https://api.example.com/orders?dry=true",
 "headers": [["Content-Type", "application/json"], ["Host", "api.example.com"]],
 "body": "eyJza3UiOiAidyJ9"}
```

A response is `{"status": 200, "headers": [[…]], "body": "…"}`.

**`-signer cmd`** gets the request as it will be sent and answers with
headers to set, headers to remove and query parameters to append. It
can't change the body:

```json
{"headers": [["X-Timestamp", "…"], ["X-Signature", "…"]],
 "remove": ["X-Hiss-Mode"],
 "query": [["signature", "…"]]}
```

**`-encrypt cmd`** runs twice for each request. `cmd request` runs first,
before signing; it gets the request and can answer with the body to send,
headers to set and headers to remove: `{"body": "…", "headers": [[…]],
"remove": [ … ]}`. Once the response is in, `cmd response` gets
`{"request": …, "response": …}`, the request as sent and the response as
received, and can answer with the body to print and check: `{"body": "…"}`.
The response's status and headers stay the server's, so checks on them test
the server.

The two calls for one request share `$GROWL_STATE`, a private directory
growl removes afterwards: a key made for the request can be kept there for
its response, and never passes through growl.

Every field of every answer is optional, so `{}` changes nothing. That
makes an encrypter that only sometimes changes a body, or one that only
reads responses (to drop a stale session on a 401, say), easy to write,
and growl doesn't claim it did anything. Instead of a base64 `"body"`, an
answer can give `"text"`. To read a text body, jq's `@base64d` decodes it:
`jq -r '.body | @base64d'`.

Any answer can list `"secrets"`, values growl then prints as `***`, such as
a token a command added:

```json
{"headers": [["Authorization", "Bearer …"]], "secrets": ["…"]}
```

The rules:

- The order is encrypt, sign, send, then decrypt.
- Headers a command returns replace any of the same name; those it names in
  `remove` are removed. `Content-Length` can't be set, and neither it nor
  `Host` can be removed. A header can't be both set and removed.
- Unknown fields are an error, so a typo doesn't quietly send an unsigned
  request.
- Every call gets `$GROWL_FILE`, `$GROWL_LINE` and `$GROWL_PROTOCOL`, the
  version of this protocol (now `2`; it goes up when answers gain fields, and
  wasn't set before). Its stderr is shown, and a non-zero exit fails the
  request with it.
- The word `request` or `response` goes after the command, as if typed
  there, so a command can be a script path with arguments.
- The output notes only what a command changed: `# signed by cmd: X-Sig;
  removed X-Hiss-Mode`. A command that changed nothing gets no note.

The last rule but one lets one script do both jobs. Pass it a word of your
own for signing, and switch on `$1`:

```sh
export GROWL_SIGNER="provider.sh sign" GROWL_ENCRYPT=provider.sh
```

```sh
case $1 in
sign)     … ;;  # answer headers to set
request)  … ;;  # answer a body, or {}
response) … ;;  # answer a body, or {}
esac
```

In `examples/signers` (they need jq, openssl and xxd), each checked by
`go test ./examples/...` against a server that verifies it:

| Script | What it does |
| --- | --- |
| `hmac-sha256.sh` | `-signer`: HMAC-SHA256 of method, path, timestamp and body hash, in `X-Signature` |
| `rsa-sha256.sh` | `-signer`: the same string, signed with an RSA private key |
| `aes-rsa.sh` | `-encrypt`: AES-256 body with an RSA-OAEP-wrapped key; decrypts the response |

Copy one and change it to match your API. In hiss, set `GROWL_SIGNER` or
`GROWL_ENCRYPT` in an environment's script to use them for every request in
that environment; the output still says when they ran.

Signing and encryption are growl's own. The files stay plain hurl, but
under hurl they go out unsigned and unencrypted.

## What's supported

| Area | Supported |
| --- | --- |
| Requests | any method, headers, `[Query]`, `[FormParams]`, `[BasicAuth]`, JSON and XML bodies, ```` ``` ```` and ```` ```json ```` blocks, `` `oneline` `` bodies |
| Responses | `HTTP 200`, `HTTP/2 200`, `HTTP *`, expected header lines under it |
| Queries | `status`, `header "Name"`, `jsonpath "$..."`, `body`, `regex`, `duration` (ms), then the `count` and `regex` filters |
| Checks | `==` `!=` `>` `>=` `<` `<=` `startsWith` `endsWith` `contains` `matches` `exists` `isEmpty`, the type checks (`isString`, `isInteger`, `isIsoDate`, `isUuid`, …), and `not` before any of them |
| Values | `"strings"`, numbers, `true`, `false`, `null`, `/regex/`, `{{variables}}` |
| Captures | `name: query`, with filters and `redact` |
| JSONPath | `$.a.b`, `$['a']`, `[0]`, `[-1]`, `[*]`, `.*`, `..name` |

It behaves like hurl in the details too. Redirects aren't followed. JSON bodies
are sent as `application/json` unless you set a type. XML bodies go as
`application/xml`, exactly as written: they must be well formed, and
`{{templates}}` in them aren't filled in. A header with several
values is a list. A captured `"7"` doesn't equal `7`. Numbers compare exactly,
so `9.50 == 9.5`. Cookies are kept between the requests of a run. In header and parameter values, `#` starts a comment;
write `\#` for a literal one.

**Not supported:** XPath and HTML; the `[Cookies]` section and
`cookie` query; multipart bodies;
`[Options]`; filters other than `count` and `regex`; JSONPath filters and slices;
`file,` and `base64,` bodies. growl stops with an error naming the
unsupported feature and its line. It never quietly skips part of a file.

## Differences from hurl

- Plain environment variables work, as well as `GROWL_VARIABLE_name`. hurl
  reads only `HURL_VARIABLE_name`, `--variable` and `--variables-file`.
- `-line`, `-to`, `-stdin` and `-check` are growl's own options.
- `-signer`, `-encrypt`, `GROWL_SIGNER` and `GROWL_ENCRYPT` are growl's own.
  hurl has no hooks for signing or encryption.
- Output: growl always prints each request and response, and hides secrets.
  Exit codes match hurl: 1 usage, 2 parse, 3 runtime, 4 assert.

## Install

```sh
go install github.com/synthlike/growl/cmd/growl@latest
```

growl needs Go 1.27 or later and uses only the standard library.
`growl -version` says which one you have; [CHANGELOG.md](CHANGELOG.md) says
what changed, with migration notes.

## Using it from hiss

In [hiss](https://github.com/synthlike/hiss), add a rule to `.hissrun`.
Pressing `enter` on a request then runs it, using the buffer as it is on
screen, unsaved edits included:

```ini
[hurl]
match = *.hurl
input = file
cmd   = growl -stdin -line "$line" "$file"
```

`input = file` matters: it sends the whole buffer, so `-line`, error
locations and `$GROWL_LINE` all count lines from the top of the file.
Without it, hiss sends only the paragraph under the cursor (or the
selection), and line numbers count from there.

For URLs and tokens, use hiss's environments (`[env]` sections with a
`source` script). The active environment's script runs before each request,
so `:env staging` points every `.hurl` file at staging. The script can fetch
secrets fresh each time, for example with `op read`.

## Staying compatible with hurl

`compat/` runs a set of requests and checks through real hurl and through
growl against the same local server, and fails wherever they disagree. Run
`go test ./compat/` with hurl installed; without hurl, it's skipped. Last
checked against hurl 8.1.0.

## License

MIT, see [LICENSE](LICENSE).
