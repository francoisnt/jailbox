"""Rules for dependency updates: the pinned keys, their formats, and which updates are pending."""

from pathlib import Path
import re

EDITOR_VERSION = r"[0-9]+(\.[0-9]+){1,3}"
IMAGE_VERSIONS = {
    "debian": r"[1-9][0-9]*",
    "alpine": r"[1-9][0-9]*\.(0|[1-9][0-9]*)",
    "fedora": r"[1-9][0-9]*",
}
PINNED_IMAGE_FILES = {
    "src/container/tinyproxy/Containerfile": ("BASE_IMAGE_ALPINE", ""),
    "src/host/frontend/Containerfile.template": ("BASE_IMAGE_DEBIAN", "docker.io/library/"),
}
# Display order is also the order in which a plan lists updates.
EDITOR_KEYS = ["CODE_VERSION", "REMOTE_SSH_VERSION", "OPEN_REMOTE_SSH_VERSION", "CODIUM_VERSION"]
FORMATS = {
    **dict.fromkeys(EDITOR_KEYS, EDITOR_VERSION),
    "CODIUM_COMMIT": r"[0-9a-f]{40}",
    **{
        f"BASE_IMAGE_{image.upper()}": f"{image}:{pattern}"
        for image, pattern in IMAGE_VERSIONS.items()
    },
    "GO_SERIES": r"1\.(0|[1-9][0-9]*)",
}
CODIUM_PAIR = ("CODIUM_VERSION", "CODIUM_COMMIT")
SHA = re.compile(FORMATS["CODIUM_COMMIT"])


def validate(key, value):
    if not isinstance(value, str) or not re.fullmatch(FORMATS[key], value):
        raise ValueError(f"invalid value for {key}: {value!r}")
    return value


def parse_update(text, partial=False):
    """Return {KEY: VALUE} in table order, refusing anything malformed.

    partial allows a VSCodium update without its build commit, which only an
    error row may record.
    """
    if not isinstance(text, str) or not text or text != text.strip() or "  " in text:
        raise ValueError(f"invalid update text: {text!r}")
    values = {}
    for token in text.split(" "):
        key, separator, value = token.partition("=")
        if not separator or key not in FORMATS:
            raise ValueError(f"unknown update key in {token!r}")
        if key in values:
            raise ValueError(f"{key} appears twice")
        values[key] = validate(key, value)
    if "CODIUM_COMMIT" in values and "CODIUM_VERSION" not in values:
        raise ValueError("CODIUM_COMMIT requires CODIUM_VERSION")
    if "CODIUM_VERSION" in values and "CODIUM_COMMIT" not in values and not partial:
        raise ValueError("CODIUM_VERSION requires CODIUM_COMMIT")
    return {key: values[key] for key in FORMATS if key in values}


def format_update(values, keys=FORMATS):
    return " ".join(f"{key}={values[key]}" for key in keys if key in values)


def version_tuple(value):
    return tuple(int(part) for part in value.split("."))


def newer(key, newest, pinned):
    if key.startswith("BASE_IMAGE_"):
        newest, pinned = newest.split(":", 1)[1], pinned.split(":", 1)[1]
    return version_tuple(newest) > version_tuple(pinned)


def read_env(path):
    """Read KEY="value" or KEY=value lines; the files are data, never evaluated."""
    return parse_env(Path(path).read_text(encoding="utf-8"))


def parse_env(text):
    values = {}
    for line in text.splitlines():
        match = re.match(r'([A-Z][A-Z0-9_]*)=(?:"([^"]*)"|([^"\s#]*)(?:\s|$))', line)
        if match:
            values[match[1]] = match[2] if match[2] is not None else match[3]
    return values


def codium_pin(pins):
    return tuple(validate(key, pins.get(key)) for key in CODIUM_PAIR)


def pending_updates(newest, pins):
    """Select newer versions in display order, without downloading build metadata."""
    result = {}
    for key in FORMATS:
        if key == "CODIUM_COMMIT":
            continue
        candidate = validate(key, newest.get(key))
        if newer(key, candidate, validate(key, pins.get(key))):
            result[key] = candidate
    return result


def update_lines(values):
    return [
        format_update(values, CODIUM_PAIR) if key == "CODIUM_VERSION" else f"{key}={value}"
        for key, value in values.items()
        if key != "CODIUM_COMMIT"
    ]
