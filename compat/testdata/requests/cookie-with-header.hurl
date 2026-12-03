# A Cookie header goes along with the cookies from earlier responses.
GET {{base}}/login
HTTP 200

POST {{base}}/echo
Cookie: extra=1
HTTP 200
