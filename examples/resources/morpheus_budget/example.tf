resource "hpe_morpheus_budget" "example" {
  name        = "Q1 Cloud Budget"
  description = "First quarter cloud spending budget"
  year        = 2025
  interval    = "year"
  # One amount per interval, in the account's currency: a single amount for a yearly budget.
  costs   = [120000]
  scope   = "account"
  enabled = true
}
