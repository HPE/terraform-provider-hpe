# The appliance's guidance settings: a singleton, so no arguments.
data "hpe_morpheus_setting_guidance" "current" {}

# The thresholds the right-size recommendations are made against.
output "right_size_thresholds" {
  value = {
    cpu_upsize_average_cpu              = data.hpe_morpheus_setting_guidance.current.cpu_upsize_average_cpu
    cpu_upsize_maximum_cpu              = data.hpe_morpheus_setting_guidance.current.cpu_upsize_maximum_cpu
    memory_upsize_minimum_free_memory   = data.hpe_morpheus_setting_guidance.current.memory_upsize_minimum_free_memory
    memory_downsize_average_free_memory = data.hpe_morpheus_setting_guidance.current.memory_downsize_average_free_memory
    memory_downsize_maximum_free_memory = data.hpe_morpheus_setting_guidance.current.memory_downsize_maximum_free_memory
  }
}
