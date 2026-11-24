# A secret stored in the cypher's object mode: each field is a separate entry
# in the secret. value_json_wo keeps the object out of the Terraform state;
# value_json keeps it in state and reads the stored object back on refresh and
# import (key order and whitespace are not changes).
resource "hpe_morpheus_cypher_secret" "tf_example_cypher_secret_object" {
  key = "apicredentials"
  value_json_wo = jsonencode({
    username = "svc-account"
    password = "password123"
    port     = 8443
  })
  ttl = 86400
}
