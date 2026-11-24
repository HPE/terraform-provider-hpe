# The Git repository Morpheus takes its tasks and workflows from.
resource "hpe_morpheus_integration_git" "automation" {
  name           = "automation"
  enabled        = true
  url            = "https://github.com/example/morpheus-automation.git"
  default_branch = "main"

  # Refresh the repository as soon as Terraform creates or changes the
  # integration, so its content is available to the tasks that follow.
  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.hpe_morpheus_integration_refresh.automation]
    }
  }
}

action "hpe_morpheus_integration_refresh" "automation" {
  config {
    integration_id = hpe_morpheus_integration_git.automation.id
  }
}

# On demand, when the repository's content changed but the integration did not:
#   terraform apply -invoke=action.hpe_morpheus_integration_refresh.automation
