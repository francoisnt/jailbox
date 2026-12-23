# Public interface declarations.
#
# Changes here drive release version suggestions:
# - Before v1.0.0, additions suggest patch and removals suggest minor.
# - After v1.0.0, removing a config key or CLI flag suggests a major bump.
# - After v1.0.0, adding a config key or CLI flag suggests a minor bump.
# - Other changes suggest a patch bump.

# Machine configuration keys. Each declared key has exactly one derived
# environment spelling: KEY -> JAILBOX_CONFIG_KEY (scalars) or contiguous
# JAILBOX_CONFIG_KEY_0.. members / a bare empty variable (arrays). The
# namespace is declared here once; adding or removing a key changes the
# derived interface.
CONFIG_SCALAR_KEYS=(
    DEV_IMAGE
    DEV_CONTAINERFILE
    DEV_BUILD_CONTEXT
    DEV_TARGET_STAGE
    MEMORY_LIMIT
    CPU_LIMIT
    PIDS_LIMIT
    EPHEMERAL_HOME
    HOME_SETUP_SCRIPT
    SETUP_INPUT_SCRIPT
    GIT_RELAY
    GIT_RELAY_PROJECT_CONFIG
)

CONFIG_ARRAY_KEYS=(
    EGRESS_ALLOW
    READONLY_PATHS
    REVIEW_REQUIRED_PATHS
    PROTECTION_ANCHORS
    WRITABLE_PATHS
    HIDDEN_PATHS
    GIT_RELAY_ALLOW
)

# Frontend-only keys: accepted in jailbox.conf for the human editor workflow,
# never part of the JAILBOX_CONFIG_* machine namespace.
FRONTEND_SCALAR_KEYS=(
    EDITOR
)

# Resource limits have literal effective defaults. Core resolves omitted
# EPHEMERAL_HOME from HOME_SETUP_SCRIPT before validating or hashing policy.
CONFIG_DEFAULTS=(
    "DEV_IMAGE="
    "DEV_CONTAINERFILE="
    "DEV_BUILD_CONTEXT="
    "DEV_TARGET_STAGE="
    "MEMORY_LIMIT=4g"
    "CPU_LIMIT=2"
    "PIDS_LIMIT=256"
    "EPHEMERAL_HOME="
    "HOME_SETUP_SCRIPT="
    "SETUP_INPUT_SCRIPT="
    "GIT_RELAY=hold"
    "GIT_RELAY_PROJECT_CONFIG=false"
    "EGRESS_ALLOW="
    "READONLY_PATHS="
    "REVIEW_REQUIRED_PATHS="
    "PROTECTION_ANCHORS="
    "WRITABLE_PATHS="
    "HIDDEN_PATHS="
    "GIT_RELAY_ALLOW="
)

# shellcheck disable=SC2034 # Mapping validated through its declared name.
FRONTEND_DEFAULTS=(
    "EDITOR="
)

CLI_FLAGS_WITH_VALUES=(
    --config
)
# shellcheck disable=SC2034 # Used by the command reference generator.
declare -A CLI_VALUE_NAMES=([--config]=PATH)

# Commands that manage sandbox containers, networks, and home state. The bare
# editor launch and --no-editor delegate lifecycle work to public up. Frontend
# commands, project initialization, and installation management are not lifecycle commands.
CLI_LIFECYCLE_COMMANDS=(
    up
    stop
    reset
    --clean
)

CLI_OTHER_COMMANDS=(
    exec
    shell
    review-prepare
    review-apply
    config-schema
    status
    connection-info
    validate
    ssh-config
    --version
    --help
)

CLI_FRONTEND_COMMANDS=(
    init
    --no-editor
    validate
    status
    shell
    exec
    review
    stop
    reset
    --clean
    --uninstall
    --version
    --help
)

CLI_ARGUMENT_COMMANDS=(exec review-prepare review-apply)
CLI_FRONTEND_ARGUMENT_COMMANDS=(exec review)

CLI_HELP=(
    "exec=Run a command: exec [--] CMD [ARG...]"
    "shell=Open an interactive login shell in a running sandbox"
    "review=Inspect, approve and integrate sandbox commits: review [BRANCH]"
    "review-prepare=Prepare checked sandbox commits: review-prepare [BRANCH]"
    "review-apply=Record approval: review-apply BRANCH CANDIDATE TOKEN"
    "--version=Show the build version without reading configuration"
    "--config=Load configuration from PATH instead of project jailbox.conf"
    "init=Create jailbox.conf and a starter Containerfile if no build file is found"
    "config-schema=Print machine configuration key names and types"
    "status=Print this project's resource inventory state"
    "up=Launch the sandbox using environment configuration"
    "--no-editor=Launch from the config file without opening an editor"
    "stop=Stop and remove this project's jailbox containers, networks, and ephemeral home"
    "reset=Save needed home files first. Stop and permanently delete all home contents, keeping the sandbox Git clone"
    "connection-info=Print validated NUL-delimited connection and workspace metadata"
    "validate=Check configuration and local launch inputs"
    "ssh-config=Print manual SSH config instructions for this project"
    "--clean=Save work first. Permanently delete containers, networks, home, runtime state, derived images and the sandbox Git clone, including uncommitted work and unpublished commits"
    "--uninstall=Remove this jailbox installation from the host"
    "--help=Show this help"
)
