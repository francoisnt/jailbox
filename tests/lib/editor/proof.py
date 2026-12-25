"""Build the remote proof extension and check the settings it reports."""

import json
import zipfile

manifest = """<?xml version="1.0" encoding="utf-8"?>
<PackageManifest Version="2.0.0" xmlns="http://schemas.microsoft.com/developer/vsx-schema/2011">
  <Metadata>
    <Identity Language="en-US" Id="jailbox-editor-proof" Version="0.0.1" Publisher="jailbox"/>
    <DisplayName>jailbox editor proof</DisplayName>
    <Description>jailbox e2e instrumentation extension</Description>
  </Metadata>
  <Installation>
    <InstallationTarget Id="Microsoft.VisualStudio.Code"/>
  </Installation>
  <Dependencies/>
  <Assets>
    <Asset Type="Microsoft.VisualStudio.Code.Manifest" Path="extension/package.json" Addressable="true"/>
  </Assets>
</PackageManifest>
"""

content_types = """<?xml version="1.0" encoding="utf-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="json" ContentType="application/json"/>
  <Default Extension="js" ContentType="application/javascript"/>
  <Default Extension="vsixmanifest" ContentType="text/xml"/>
</Types>
"""


def build_extension(src, out):
    with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("[Content_Types].xml", content_types)
        z.writestr("extension.vsixmanifest", manifest)
        for name in ("package.json", "extension.js"):
            z.write(src / name, f"extension/{name}")


def check_settings(settings_path, ssh_config, root):
    expected = {
        "remote.SSH.configFile": str(ssh_config),
        "files.readonlyFromPermissions": True,
        "remote.SSH.enableAgentForwarding": False,
        "remote.autoForwardPorts": False,
    }
    try:
        label = str(settings_path.resolve().relative_to(root.resolve()))
    except ValueError:
        label = str(settings_path)
    try:
        actual = json.loads(settings_path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as error:
        raise ValueError(f"Cannot read editor settings {label}: {error}")
    if not isinstance(actual, dict):
        raise ValueError(f"Editor settings mismatch in {label}: expected a JSON object")
    differences = []
    for key, value in expected.items():
        if key not in actual:
            differences.append(f"{key}: missing; expected {value!r}")
        elif type(actual[key]) is not type(value) or actual[key] != value:
            differences.append(f"{key}: expected {value!r}; got {actual[key]!r}")
    for key in actual.keys() - expected.keys():
        differences.append(f"unexpected setting: {key}")
    if differences:
        raise ValueError(f"Editor settings mismatch in {label}:\n  " + "\n  ".join(differences))
