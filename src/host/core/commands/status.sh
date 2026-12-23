# commands — status

# Inventory is independent of policy, retention labels, SSH state, and health.
# Discard even existence output: a failed engine must not leak plausible
# success bytes onto the machine stream. Probe every resource before publishing.
run_status() {
    local -a inventory=()
    require_command podman
    initialize_project_names
    project_resource_targets inventory || return 1
    core_tool inventory status "${inventory[@]}"
}
