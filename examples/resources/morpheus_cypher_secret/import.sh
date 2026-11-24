# A cypher secret is imported by its key (the path below the secret/ mount, as
# configured). The import reads the secret into state as value (a string) or
# value_json (an object). To keep a write-only secret out of the state file
# from the start, append the sha256 digest of the configured value instead.
terraform import hpe_morpheus_cypher_secret.tf_example_cypher_secret apipassword
terraform import hpe_morpheus_cypher_secret.tf_example_cypher_secret "apipassword#value_wo=<sha256 hex>"
terraform import hpe_morpheus_cypher_secret.tf_example_cypher_secret_object "apicredentials#value_json_wo=<sha256 hex>"
