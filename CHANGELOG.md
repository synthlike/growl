# Changelog

Interface changes come with migration notes. The hook protocol's version is
in `$GROWL_PROTOCOL` from v0.5.0 on.

## Unreleased

- `-check` parses a file and reports each variable that wouldn't be
  defined, without sending anything or running `-signer` or `-encrypt`.
- XML request bodies, sent as written as `application/xml`, as hurl sends
  them. They must be well formed; `{{templates}}` in them aren't filled in,
  as in hurl.

## v0.5.0

The hook commands (`-signer`, `-encrypt`) get back what v0.4.0 took away,
and pass-through commands get quieter. Protocol 2.

- Answers can list `"remove": ["X-Name"]`, headers to remove from the
  request, in the signer's answer and the encrypter's `request` answer.
  `Host` and `Content-Length` can't be removed, and a header can't be both
  set and removed.
- Any answer can list `"secrets"`, values growl prints as `***`.
- Every field is optional, `"body"` included: `{}` changes nothing. An
  encrypter that only reads responses answers `{}` to `request`.
- `"text"` gives a body as plain text, instead of base64 `"body"`.
- Notes say only what changed. A body or header returned unchanged isn't
  listed, removed headers are (`; removed X-Name`), and a command that
  changed nothing gets no note, `# body decrypted by` included.
- Every call gets `GROWL_PROTOCOL=2`.
- `-version` prints the version growl was built from.

Migrating from v0.4.0: nothing breaks. Scripts can drop the echoed body
(answer `{}` instead of `{"body": .body}`), answer `"text"` instead of
base64-encoding, and move secrets and marker headers into `"secrets"` and
`"remove"`. One script can serve both roles: set
`GROWL_SIGNER="provider.sh sign"` and `GROWL_ENCRYPT=provider.sh`, and
switch on `$1` (`sign`, `request`, `response`).

## v0.4.0 (2026-12-03)

- `-signer` is split into `-signer` and `-encrypt`, with a strict protocol.
- Cookies are kept between the requests of a run.
- `regex` query and filter.
- `#` comments after request, HTTP and section lines.

Migrating from v0.3.0: the single `-signer` command with its envelope
(`phase`, `file`, `line`, `request`, `state`, `secrets`, `body_base64`)
is gone.

- Signing: `-signer cmd` now gets the bare request (headers sorted, `Host`
  included, body always base64) and answers `{"headers": [[…]], "query":
  [[…]]}`. It can't change the body.
- Encryption: `-encrypt cmd` runs as `cmd request`, answering
  `{"body": "<base64>", "headers": [[…]]}`, and as `cmd response`, getting
  `{"request": …, "response": …}` and answering `{"body": "<base64>"}`.
  The response's status and headers can't be changed.
- State: keep it in files under `$GROWL_STATE`, shared by both calls of one
  request, instead of returning `"state"`.
- File and line: read `$GROWL_FILE` and `$GROWL_LINE`.
- Secrets: not in v0.4.0; back in v0.5.0.
- Unknown answer fields are now an error.

## v0.3.0 (2026-11-13)

- `[BasicAuth]` and `[FormParams]`.
- Header and param values read as hurl does (`#` comments, `\` escapes).
- `-signer` to sign requests and decrypt responses, with HMAC, RSA and
  AES+RSA examples.

## v0.2.0 (2026-11-12)

- `-variable` and `-variables-file`, with hurl's precedence, file format
  and typing.

## v0.1.0 (2026-11-12)

- Requests, asserts, captures, `-line` and `-to`, redaction, and the
  compat suite against hurl 8.1.0.
