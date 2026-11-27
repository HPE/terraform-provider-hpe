# A plan only one tenant can see, offered in one group. The owning tenant
# always sees its own plans and is not listed in tenant_ids.
resource "hpe_morpheus_service_plan" "scoped" {
  name                = "CustomerPlan"
  code                = "customerplan"
  provision_type_code = "kvm"
  max_memory          = 4294967296
  max_storage         = 21474836480
  cores_per_socket    = 1

  visibility = "private"
  tenant_ids = [hpe_morpheus_tenant.customer.id]
  resource_permissions = {
    group_ids = [hpe_morpheus_group.customer.id]
  }
}
