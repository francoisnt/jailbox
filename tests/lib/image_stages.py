"""Keep prepared images and real session stages aligned."""

import os
import shutil

IMAGES = ("debian", "alpine", "fedora")
STAGES = (*IMAGES, "egress")


def selected_editor():
    return os.getenv("JAILBOX_EDITOR") or ("codium" if shutil.which("codium") else "code")


def editor_images(editor):
    # VS Code Remote SSH cannot attach to Alpine. Egress reuses Debian.
    return [name for name in IMAGES if name != "alpine" or editor == "codium"]
