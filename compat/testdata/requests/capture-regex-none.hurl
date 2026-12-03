# A regex capture that matches nothing fails the request.
GET {{base}}/redirect
HTTP 302
[Captures]
id: header "Location" regex "/orders/(\\d+)"
