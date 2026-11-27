data "hpe_morpheus_budget" "example" {
  name = "Q1 Cloud Budget"
}

# The amounts and the spend recorded against them, per interval.
output "budget_intervals" {
  value = data.hpe_morpheus_budget.example.intervals
}
