# Capture part of a header with regex, and use it in the next request.
GET {{base}}/redirect
HTTP 302
[Captures]
page: header "Location" regex "^/(\\w+)$"

POST {{base}}/echo
[Query]
page: {{page}}
HTTP 200
