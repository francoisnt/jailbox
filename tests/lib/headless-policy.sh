# Machine attachment policy for the headless runtime fixture.
# The fixture explicitly lists its protection anchors in config/runtime.conf;
# frontend composition must preserve both anchors under either selection.
headless_attachment_policy() {
    export JAILBOX_CONFIG_GIT_RELAY=off
    export JAILBOX_CONFIG_PROTECTION_ANCHORS_0=jailbox.conf
    export JAILBOX_CONFIG_PROTECTION_ANCHORS_1=config/runtime.conf
    export JAILBOX_CONFIG_READONLY_PATHS_0=protected-policy
}
