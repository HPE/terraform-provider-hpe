# The credentials never reach the plan or the state: they are write-only
# attributes. Read them from a secret store or an ephemeral resource.
variable "k8s_api_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

data "hpe_morpheus_cluster_layout" "external" {
  name = "External Kubernetes 1.33"
}

data "hpe_morpheus_service_plan" "external" {
  name                = "Default External"
  provision_type_code = "external"
}

resource "hpe_morpheus_cluster" "example_external_kubernetes" {
  name        = "my-k8s"
  description = "An existing Kubernetes cluster registered with Morpheus"
  cloud_id    = 1
  group_id    = 1
  layout_id   = data.hpe_morpheus_cluster_layout.external.id

  config_external_kubernetes = {
    api_url      = "https://10.0.0.5:6443"
    api_token_wo = var.k8s_api_token
  }

  server = {
    service_plan_id = data.hpe_morpheus_service_plan.external.id
  }
}
