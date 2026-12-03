# Cookies a response sets go with later requests in the same run, by path.
GET {{base}}/login
HTTP 200

POST {{base}}/echo
HTTP 200
