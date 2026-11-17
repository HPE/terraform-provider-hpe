# Narrow server-side wherever possible. Every instance the arguments admit is
# fetched before the provider does anything with it, and on a large estate
# that is expensive: it happens on every plan and every apply.
#
# instance_id is the cheapest read of all when the ids are already known.
data "hpe_morpheus_instances" "known" {
  instance_id = [94, 95]
}

# The server-side arguments combine: an instance must satisfy all of them.
# cloud_id, group_id, status, environment and instance_type are exact matches
# applied by the API; phrase is a case-insensitive substring of the name.
data "hpe_morpheus_instances" "running_in_cloud" {
  cloud_id = 3
  status   = "running"
}

# Filter blocks are applied by the provider once the matching instances have
# been fetched, so they can express patterns the API cannot. Values are Go
# regular expressions and are unanchored, so anchor them when that is what you
# mean.
#
# Combine them with the server-side arguments rather than relying on them
# alone: the arguments decide how much is fetched, the blocks only decide what
# survives. A single-valued filter on name that starts with a literal is the
# one block that also narrows the fetch.
data "hpe_morpheus_instances" "by_name" {
  cloud_id = 3

  filter {
    name   = "name"
    values = ["^web-"]
  }

  filter {
    name   = "status"
    values = ["running"]
  }
}

# The ids of the matching instances. instances is a set, so it cannot be
# indexed; sort the ids to pick one deterministically, or use one() when
# exactly one match is expected.
output "instance_ids" {
  value = sort([for instance in data.hpe_morpheus_instances.by_name.instances : instance.id])
}
