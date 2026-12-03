# Request, HTTP and section lines can end with a comment.
GET {{base}}/shop # the shop
HTTP 200 # found
[Captures] # for the next request
id: jsonpath "$.id"
[Asserts]#no space
jsonpath "$.name" == "Dune"

POST {{base}}/echo	# a tab before it
[Query]   # spaces before it
n: {{id}}
HTTP 200
