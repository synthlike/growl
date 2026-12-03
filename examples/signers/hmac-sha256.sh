#!/bin/sh
# growl -signer example: HMAC-SHA256 request signing.
#
#   HMAC_SECRET=… growl -signer examples/signers/hmac-sha256.sh api.hurl
#
# Signs METHOD \n PATH?QUERY \n TIMESTAMP \n hex(sha256(body)) and adds
# X-Timestamp and X-Signature (base64). APIs differ in what they sign and
# where the signature goes: change string_to_sign and the headers to match.
# Needs jq and openssl.
set -eu
: "${HMAC_SECRET:?set HMAC_SECRET}"
req=$(cat)
q() { printf '%s' "$req" | jq "$@"; }

method=$(q -r .method)
path=$(q -r '.url | sub("^[a-zA-Z]+://[^/]+"; "") | if . == "" then "/" else . end')
ts=$(date -u +%Y-%m-%dT%H:%M:%SZ)
hash=$(q -r .body | openssl base64 -d -A | openssl dgst -sha256 -r | cut -d' ' -f1)
string_to_sign=$(printf '%s\n%s\n%s\n%s' "$method" "$path" "$ts" "$hash")
sig=$(printf '%s' "$string_to_sign" | openssl dgst -sha256 -hmac "$HMAC_SECRET" -binary | openssl base64 -A)

jq -n --arg ts "$ts" --arg sig "$sig" '{headers: [["X-Timestamp", $ts], ["X-Signature", $sig]]}'
