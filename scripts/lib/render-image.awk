# The bootstrap runs without Python. Read only the requested assignment as
# data, accepting the same image tags as the dependency update tools.
FILENAME == ARGV[1] {
    if (index($0, key "=") != 1) next
    value = substr($0, length(key) + 2)
    sub(/[ \t]+(#.*)?$/, "", value)
    if (value ~ /^"[^"]*"$/) value = substr(value, 2, length(value) - 2)
    if (++pins != 1) exit 1
    if (key == "BASE_IMAGE_ALPINE" && value ~ /^alpine:[1-9][0-9]*[.](0|[1-9][0-9]*)$/) image = value
    if (key == "BASE_IMAGE_DEBIAN" && value ~ /^debian:[1-9][0-9]*$/) image = value
    next
}
toupper($1) == "FROM" {
    if (++bases != 1 || !image || $0 != "FROM " prefix "@" key "@") exit 1
    $0 = "FROM " prefix image
}
{ print }
END { if (bases != 1) exit 1 }
