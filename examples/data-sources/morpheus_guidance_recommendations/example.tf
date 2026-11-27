# The open recommendations: those not yet acted on, ignored or resolved.
data "hpe_morpheus_guidance_recommendations" "open" {}

# Every recommendation, open or not.
data "hpe_morpheus_guidance_recommendations" "all" {
  state = "any"
}

# Resize recommendations of warning severity for one cloud.
data "hpe_morpheus_guidance_recommendations" "resize" {
  type     = "Sizing"
  severity = "warning"
  cloud_id = 1
}

# Keyed by the recommendation's id: one resource can have several
# recommendations. A recommendation with nothing to save reports an amount of
# 0 (or none), so those are left out here.
output "estimated_savings" {
  value = {
    for r in data.hpe_morpheus_guidance_recommendations.open.recommendations :
    tostring(r.id) => {
      resource = r.resource_name
      amount   = r.savings_amount
      currency = r.savings_currency
    } if coalesce(r.savings_amount, 0) > 0
  }
}
