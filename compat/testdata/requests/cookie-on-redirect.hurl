# A redirect's cookies are kept, though it isn't followed.
GET {{base}}/login?redirect=1
HTTP 302

POST {{base}}/echo
HTTP 200
