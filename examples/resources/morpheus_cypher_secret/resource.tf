# A secret in the Cypher secret/ mount, kept out of the Terraform state:
# value_wo is written to Morpheus but never stored; a change is detected
# through a digest kept in private state, and a change made in Morpheus
# itself is detected on refresh and the configured value written back.
resource "hpe_morpheus_cypher_secret" "tf_example_cypher_secret" {
  key      = "apipassword"
  value_wo = "password123"
  ttl      = 86400
}

# The same secret with its value in state (readable through the data source
# and by other resources that cannot take an ephemeral value).
# resource "hpe_morpheus_cypher_secret" "in_state" {
#   key   = "apipassword-in-state"
#   value = "password123"
# }
