#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/source" "$tmp/project" "$tmp/bin"
cp -R "$ROOT/src" "$ROOT/scripts" \
    "$ROOT/README.md" "$ROOT/LICENSE" "$ROOT/docs" "$tmp/source/"
cat > "$tmp/bin/podman" <<'STUB'
#!/bin/bash
echo 'Podman must not be called' >&2
exit 99
STUB
chmod +x "$tmp/bin/podman"
export PATH="$tmp/bin:$PATH"
# shellcheck disable=SC2016 # Deliberate shell syntax must remain inert data.
printf 'invalid configuration $(touch should-not-exist)\n' > "$tmp/project/jailbox.conf"
cd "$tmp/project"
export JAILBOX_CONFIG_UNDECLARED=invalid
"$tmp/source/src/jailcore" --version > "$tmp/out" 2> "$tmp/err"
printf 'jailbox dev\n' > "$tmp/expected"
cmp "$tmp/expected" "$tmp/out"
[[ ! -s "$tmp/err" && ! -e should-not-exist ]]
if "$tmp/source/src/jailcore" --version extra > "$tmp/out" 2> "$tmp/err"; then exit 1; fi
[[ ! -s "$tmp/out" ]]

for value in '' 'garbage' '1.2.3' $'1.2.3\n\n' $'01.2.3\n' $'1.2.3\r\n' $'1.2.3\nother\n'; do
    printf '%s' "$value" > "$tmp/source/src/VERSION"
    if "$tmp/source/src/jailcore" --version > "$tmp/out" 2> "$tmp/err"; then exit 1; fi
    [[ ! -s "$tmp/out" && -s "$tmp/err" ]]
done
printf '1.2.3\0\n' > "$tmp/source/src/VERSION"
if "$tmp/source/src/jailcore" --version > "$tmp/out" 2> "$tmp/err"; then exit 1; fi
[[ ! -s "$tmp/out" && -s "$tmp/err" ]]
printf '1.2.3\n' > "$tmp/source/src/VERSION"
# Substituting a stamp cannot make a dev binary impersonate a release.
if "$tmp/source/src/jailcore" --version > "$tmp/out" 2> "$tmp/err"; then exit 1; fi
[[ ! -s "$tmp/out" && -s "$tmp/err" ]]
if bash "$tmp/source/scripts/build-tarball.sh" v1.2.4 > "$tmp/out" 2> "$tmp/err"; then exit 1; fi
grep -q 'existing VERSION stamp' "$tmp/err"
rm "$tmp/source/src/VERSION"
ln -s /missing-stamp "$tmp/source/src/VERSION"
if "$tmp/source/src/jailcore" --version > "$tmp/out" 2> "$tmp/err"; then exit 1; fi
[[ ! -s "$tmp/out" && -s "$tmp/err" ]]
if bash "$tmp/source/scripts/build-tarball.sh" v1.2.4 > "$tmp/out" 2> "$tmp/err"; then exit 1; fi
rm "$tmp/source/src/VERSION"

# A new runtime module ships automatically; repository-only files do not.
printf '#!/bin/bash\ntrue\n' > "$tmp/source/src/host/future.sh"
bash "$tmp/source/scripts/build-tarball.sh" v1.2.3 > /dev/null
[[ ! -e "$tmp/source/src/VERSION" ]]
dist="$tmp/source/dist"
mkdir "$tmp/extracted"
tar -xzf "$dist/jailbox-v1.2.3-linux-amd64.tar.gz" -C "$tmp/extracted"
tree="$tmp/extracted/jailbox-v1.2.3"
cmp "$tmp/source/src/host/future.sh" "$tree/host/future.sh"
[[ ! -e "$tree/src" && ! -e "$tree/scripts" && ! -e "$tree/tests" ]]
[[ ! -e "$tree/public-api.sh" ]]

repack() {
    (cd "$tmp/extracted" && tar -czf "$dist/jailbox-v1.2.3-linux-amd64.tar.gz" jailbox-v1.2.3)
    cp "$dist/jailbox-v1.2.3-linux-amd64.tar.gz" "$dist/jailbox-latest-linux-amd64.tar.gz"
    (
        cd "$dist"
        if command -v sha256sum >/dev/null 2>&1; then
            sha256sum ./*.tar.gz install.sh
        else
            shasum -a 256 ./*.tar.gz install.sh
        fi
    ) | sed 's@  [.]\/@  @' > "$dist/SHA256SUMS"
}
reject_artifact() {
    repack
    if bash "$ROOT/scripts/validate-release.sh" v1.2.3 "$dist" > "$tmp/out" 2> "$tmp/err"; then exit 1; fi
    [[ -s "$tmp/err" ]]
}
rm "$tree/VERSION"
reject_artifact
printf 'malformed\n' > "$tree/VERSION"
reject_artifact
printf '1.2.4\n' > "$tree/VERSION"
reject_artifact
printf '1.2.3\n' > "$tree/VERSION"
rm "$tree/jailbox"
reject_artifact
ln -s libexec/jailbox "$tree/jailbox"
chmod 644 "$tree/jailcore"
reject_artifact
chmod 755 "$tree/jailcore"
mv "$tree/libexec/jailbox" "$tmp/frontend"
cp "$tree/libexec/jailbox-core" "$tree/libexec/jailbox"
reject_artifact
mv "$tmp/frontend" "$tree/libexec/jailbox"
rm "$tree/jailcore"
ln -s libexec/jailbox "$tree/jailcore"
reject_artifact
rm "$tree/jailcore"
ln -s libexec/jailbox-core "$tree/jailcore"
repack
bash "$ROOT/scripts/validate-release.sh" v1.2.3 "$dist"
# Checksum-valid but mismatched installer assets must not pass validation.
cp "$dist/install.sh" "$tmp/original-installer"
printf '\n# different standalone installer\n' >> "$dist/install.sh"
reject_artifact
cp "$tmp/original-installer" "$dist/install.sh"
# Matching installers with missing or incorrect pins must also be rejected.
for pin in '' v1.2.4; do
    sed "s/^RELEASE_VERSION=.*/RELEASE_VERSION=\"$pin\"/" "$tmp/original-installer" > "$dist/install.sh"
    cp "$dist/install.sh" "$tree/install.sh"
    reject_artifact
    grep -Fq 'release installer pin differs' "$tmp/err"
done
cp "$tmp/original-installer" "$dist/install.sh"
cp "$tmp/original-installer" "$tree/install.sh"
repack
bash "$ROOT/scripts/validate-release.sh" v1.2.3 "$dist"
# Check hook markers and version stamps even for a foreign architecture.
# Repack with valid checksums so each rejection tests the binary itself.
helper="$tree/libexec/linux-arm64/jailbox-container"
cp -p "$helper" "$tmp/helper"
printf 'LIFECYCLE_FAULT_AT' >> "$helper"
reject_artifact
grep -Fq 'includes lifecycle test hooks' "$tmp/err"
cp -p "$tmp/helper" "$helper"
python3 -c 'import sys
data = open(sys.argv[1], "rb").read()
stale = data.replace(b"jailbox-build-version:1.2.3:", b"jailbox-build-version:1.2.4:")
assert stale != data
open(sys.argv[1], "wb").write(stale)' "$helper"
reject_artifact
grep -Fq 'packaged program for linux-arm64 is not stamped with 1.2.3' "$tmp/err"
cp -p "$tmp/helper" "$helper"
repack
bash "$ROOT/scripts/validate-release.sh" v1.2.3 "$dist"
printf 'bad\n' > "$dist/SHA256SUMS"
if bash "$ROOT/scripts/validate-release.sh" v1.2.3 "$dist" > /dev/null 2>&1; then exit 1; fi
repack
printf 'different' >> "$dist/jailbox-latest-linux-amd64.tar.gz"
if bash "$ROOT/scripts/validate-release.sh" v1.2.3 "$dist" > /dev/null 2>&1; then exit 1; fi
echo 'Version and artifact tests passed'
