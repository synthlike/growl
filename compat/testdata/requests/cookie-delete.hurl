# A cookie with Max-Age=0 is dropped.
GET {{base}}/login
HTTP 200

GET {{base}}/logout
HTTP 200

POST {{base}}/echo
HTTP 200
