#!/bin/sh
# growl -encrypt example: hybrid AES + RSA encryption of request and
# response bodies.
#
#   SERVER_PUBLIC_KEY=server.pub growl -encrypt examples/signers/aes-rsa.sh api.hurl
#
# request: the body is encrypted with a fresh AES-256-CBC key and IV and
# sent base64-encoded; the key goes in X-Encrypted-Key, wrapped with the
# server's RSA public key (OAEP, SHA-256), and the IV in X-IV. The key stays
# in $GROWL_STATE, which growl removes after the response.
# response: when it carries X-IV, its base64 body is decrypted with the
# same key, so growl prints and checks the plaintext; otherwise the answer
# is {} and the body is left as it is. Status and headers are always the
# server's.
# Schemes differ (GCM, key per response, where the IV goes): adapt to match.
# Needs jq, openssl and xxd.
set -eu
in=$(cat)
q() { printf '%s' "$in" | jq "$@"; }

case ${1:-} in
request)
	: "${SERVER_PUBLIC_KEY:?set SERVER_PUBLIC_KEY to the server PEM public key file}"
	openssl rand -hex 32 >"$GROWL_STATE/key"
	key=$(cat "$GROWL_STATE/key")
	iv=$(openssl rand -hex 16)
	sealed=$(q -r .body | openssl base64 -d -A | openssl enc -aes-256-cbc -K "$key" -iv "$iv" | openssl base64 -A)
	wrapped=$(printf '%s' "$key" | xxd -r -p |
		openssl pkeyutl -encrypt -pubin -inkey "$SERVER_PUBLIC_KEY" \
			-pkeyopt rsa_padding_mode:oaep -pkeyopt rsa_oaep_md:sha256 | openssl base64 -A)
	iv64=$(printf '%s' "$iv" | xxd -r -p | openssl base64 -A)
	# What's sent is the base64 text $sealed, so it can go back as "text".
	jq -n --arg text "$sealed" --arg wk "$wrapped" --arg iv "$iv64" \
		'{text: $text, headers: [["Content-Type", "text/plain"], ["X-Encrypted-Key", $wk], ["X-IV", $iv]]}'
	;;
response)
	iv64=$(q -r '[.response.headers[] | select(.[0] | ascii_downcase == "x-iv") | .[1]][0] // ""')
	if [ -z "$iv64" ]; then
		echo '{}' # not encrypted: leave it as it is
		exit 0
	fi
	key=$(cat "$GROWL_STATE/key")
	iv=$(printf '%s' "$iv64" | openssl base64 -d -A | xxd -p | tr -d '\n')
	# The body is base64 text, so @base64d gives it back as text.
	plain=$(q -r '.response.body | @base64d' | openssl base64 -d -A |
		openssl enc -d -aes-256-cbc -K "$key" -iv "$iv" | openssl base64 -A)
	jq -n --arg body "$plain" '{body: $body}'
	;;
*)
	echo "usage: aes-rsa.sh request|response" >&2
	exit 2
	;;
esac
