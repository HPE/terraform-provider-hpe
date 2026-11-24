// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

//go:generate ../../../../bin/render -out examples/resources/morpheus_cypher_secret/resource.tf example.tf.tmpl Name tf_example_cypher_secret Key apipassword Value password123 Ttl 86400
//go:generate ../../../../bin/render -out examples/resources/morpheus_cypher_secret/resource_object.tf example_object.tf.tmpl Name tf_example_cypher_secret_object Key apicredentials
