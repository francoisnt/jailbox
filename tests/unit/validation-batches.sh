#!/bin/bash
# Batched checks retain each refusal and reject malformed/failed producers.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
payload_path=$PATH
(
    # Exercise the runtime mount assertions with an independent SSH responder.
    # shellcheck source=tests/integration/runtime-security.sh
    source "$ROOT/tests/integration/runtime-security.sh"
    mkdir "$tmp/transport" "$tmp/runtime-project"
    printf 'unchanged\n' > "$tmp/runtime-project/Dockerfile"
    printf '#!%s -IB\n' "$(command -v python3)" > "$tmp/transport/ssh"
    cat "$ROOT/tests/fixtures/readiness-ssh.py" >> "$tmp/transport/ssh"
    chmod 755 "$tmp/transport/ssh"
    export READINESS_CALLS="$tmp/ssh-calls" READINESS_PAYLOAD="$tmp/payload"
    export READINESS_RUNTIME=true READINESS_REPLY=$'ok\n'
    PATH="$tmp/transport:$payload_path" wrapper_test Decoys "$ROOT/src" fixture-config "$tmp/runtime-project"
    cmp "$ROOT/src/container/checks/validate-session.sh" "$tmp/payload"
    [[ $(wc -l < "$tmp/ssh-calls") = 3 ]] || fail 'missing runtime checks'
)
# Execute the real payload against fixture kernel files. Only absolute input
# locations are redirected; the predicates and awk programs stay unchanged.
# Socket checks must also use fixture paths: CI hosts may run Docker or Podman.
mkdir "$tmp/project" "$tmp/bin"
cp "$ROOT/tests/fixtures/validation-id.sh" "$tmp/bin/id"
chmod 755 "$tmp/bin/id"
chmod 700 "$tmp/project"
printf key > "$tmp/authorized"
chmod 600 "$tmp/authorized"
sed -e "s@/run/jailbox-sshd/authorized_keys@$tmp/authorized@g" \
    -e "s@/usr/local/lib/jailbox/@$ROOT/src/container/runtime/lib/jailbox/@g" \
    -e "s@/var/run/docker.sock@$tmp/docker.sock@g" \
    -e "s@/run/podman/podman.sock@$tmp/podman.sock@g" \
    -e "s@/proc/self/mountinfo@$tmp/mountinfo@g" \
    -e "s@/proc/1/status@$tmp/process@g" \
    -e "s@/proc/net/ipv6_route@$tmp/ipv6@g" \
    -e "s@/proc/net/route@$tmp/route@g" \
    "$ROOT/src/container/checks/validate-session.sh" > "$tmp/remote"
paths=(/ '/project with spaces/policy' $'/literal\\path\nnext')
mounts() {
    local path encoded
    for path in "${paths[@]}"; do
        encoded=${path//\\/\\134}
        encoded=${encoded// /\\040}
        encoded=${encoded//$'\n'/\\012}
        printf '1 0 0:1 / %s ro - tmpfs tmpfs ro\n' "$encoded"
    done > "$tmp/mountinfo"
}
healthy() {
    mounts
    printf 'CapEff:\t0000000000000000\nCapBnd:\t0000000000000000\nNoNewPrivs:\t1\n' > "$tmp/process"
    printf 'Iface Destination\neth0 01000000\n' > "$tmp/route"
    : > "$tmp/ipv6"
}
remote() { PATH="$tmp/bin:$payload_path" bash -s -- full "$tmp/project" '' true 0 0 "${#paths[@]}" "${paths[@]}" < "$tmp/remote"; }
healthy
result=$(remote)
[[ "$result" = ok ]] || fail "healthy remote payload rejected: $result"
for identity in missing-user missing-group root managed-mismatch wrong-uid wrong-gid; do
    [[ $(VALIDATION_ID_CASE="$identity" remote) = identity ]] || fail "invalid remote identity accepted: $identity"
done
for field in CapEff CapBnd NoNewPrivs; do
    healthy
    sed "/^$field:/d" "$tmp/process" > "$tmp/changed"
    mv "$tmp/changed" "$tmp/process"
    [[ $(remote) = hardening ]] || fail "missing $field accepted"
done
healthy
printf 'CapEff:\t0000000000000001\n' > "$tmp/process"
[[ $(remote) = hardening ]] || fail 'capabilities accepted'
healthy
sed '2s/ ro / rw /' "$tmp/mountinfo" > "$tmp/changed"
mv "$tmp/changed" "$tmp/mountinfo"
[[ $(remote) = mount:1 ]] || fail 'writable protected mount accepted'
healthy
sed '3d' "$tmp/mountinfo" > "$tmp/changed"
mv "$tmp/changed" "$tmp/mountinfo"
[[ $(remote) = mount:2 ]] || fail 'missing protected mount accepted'
setup_path="$tmp/project/setup-input.sh"
setup_remote() {
    PATH="$tmp/bin:$payload_path" bash "$tmp/remote" "$1" "$tmp/project" '' true 0 0 "${#paths[@]}" "${paths[@]}" "$setup_path"
}
healthy
[[ $(setup_remote full) = ok ]] || fail 'attachment refused an absent setup path'
[[ $(setup_remote launch) = mount:3 ]] || fail 'launch allowed an absent setup path'
touch "$setup_path"
[[ $(setup_remote full) = mount:3 ]] || fail 'attachment accepted an unprotected replacement for a setup script'
printf '2 0 0:1 / %s ro - tmpfs tmpfs ro\n' "$setup_path" >> "$tmp/mountinfo"
[[ $(setup_remote full) = ok ]] || fail 'attachment refused a read-only setup bind'
healthy
rm "$setup_path"
ln -s "$tmp/missing-destination" "$setup_path"
[[ $(setup_remote full) = mount:3 ]] || fail 'attachment accepted a dangling setup script link'
rm "$setup_path"
healthy
head -1 "$tmp/mountinfo" >> "$tmp/duplicate"
cat "$tmp/duplicate" >> "$tmp/mountinfo"
[[ $(remote) = mount:0 ]] || fail 'duplicate mount accepted'
healthy
rm "$tmp/authorized"
[[ $(remote) = authorized-keys ]] || fail 'missing authentication file accepted'
printf key > "$tmp/authorized"
chmod 600 "$tmp/authorized"
proxy=http://10.0.0.2:8888
proxy_remote() {
    HTTP_PROXY="$proxy" HTTPS_PROXY="$proxy" http_proxy="$proxy" https_proxy="$proxy" \
        NO_PROXY=localhost,127.0.0.1 no_proxy=localhost,127.0.0.1 \
        PATH="$tmp/bin:$payload_path" bash -s -- full "$tmp/project" "$proxy" true 0 0 "${#paths[@]}" "${paths[@]}" < "$tmp/remote"
}
[[ $(proxy_remote) = ok ]] || fail 'healthy proxy session rejected'
[[ $(PATH="$tmp/bin:$payload_path" HTTP_PROXY=wrong bash "$tmp/remote" full "$tmp/project" "$proxy" true 0 0 "${#paths[@]}" "${paths[@]}") = proxy-env ]] || fail 'wrong proxy environment accepted'
printf 'eth0 00000000\n' >> "$tmp/route"
[[ $(proxy_remote) = direct-route ]] || fail 'direct IPv4 route accepted'
healthy
printf '00000000000000000000000000000000 00 unused eth0\n' > "$tmp/ipv6"
[[ $(proxy_remote) = direct-route ]] || fail 'direct IPv6 route accepted'
healthy
# The same payload observes lanes without mutation for attachment, and only
# launch probes directories. File-only policies must never create a sibling.
mkdir "$tmp/project/lane"
printf original > "$tmp/project/file"
chmod 755 "$tmp/project/lane"
chmod 644 "$tmp/project/file"
healthy
printf '2 0 0:1 / %s ro - tmpfs tmpfs ro\n' "$tmp/project" >> "$tmp/mountinfo"
printf '3 0 0:1 / %s rw - tmpfs tmpfs rw\n' "$tmp/project/lane" "$tmp/project/file" >> "$tmp/mountinfo"
lane_remote() {
    PATH="$tmp/bin:$payload_path" bash "$tmp/remote" "$1" "$tmp/project" '' false 2 0 2 \
        "$tmp/project/lane" "$tmp/project/file" / "$tmp/project"
}
touch -t 200001010000 "$tmp/lane-timestamp" "$tmp/project/lane"
[[ $(lane_remote full) = ok ]] || fail 'read-only base produced false project-write refusal'
[[ ! "$tmp/project/lane" -nt "$tmp/lane-timestamp" ]] || fail 'read-only validation changed lane timestamp'
[[ $(lane_remote launch) = ok ]] || fail 'directory launch probe failed'
[[ "$tmp/project/lane" -nt "$tmp/lane-timestamp" ]] || fail 'launch did not exercise directory write probe'
[[ -z $(find "$tmp/project/lane" -mindepth 1 -print) ]] || fail 'launch marker leaked'
[[ $(cat "$tmp/project/file") = original ]] || fail 'validator modified a user file'
(
    # A failing allocation must never run during attachment or file-only launch.
    # shellcheck disable=SC2329
    mktemp() { return 42; }
    export -f mktemp
    [[ $(lane_remote full) = ok ]] || fail 'attachment attempted marker allocation'
    [[ $(lane_remote launch) = lane-write ]] || fail 'failed marker allocation accepted'
    [[ $(PATH="$tmp/bin:$payload_path" bash "$tmp/remote" launch "$tmp/project" '' false 1 0 2 \
        "$tmp/project/file" / "$tmp/project") = ok ]] || fail 'file-only launch attempted a marker'
)
(
    # Failure with plausible output must still clean up only its own marker.
    # shellcheck disable=SC2329
    mktemp() { command mktemp "$@"; return 42; }
    export -f mktemp
    [[ $(lane_remote launch) = lane-write ]] || fail 'failed marker producer accepted'
)
[[ -z $(find "$tmp/project/lane" -mindepth 1 -print) ]] || fail 'failed allocation leaked marker'
for failure in status signal; do
    (
        export PROBE_FAIL_ONCE="$tmp/probe-failed-$failure" PROBE_FAILURE="$failure"
        # shellcheck disable=SC2329
        rm() {
            if [[ ! -e "$PROBE_FAIL_ONCE" ]]; then
                : > "$PROBE_FAIL_ONCE"
                if [[ "$PROBE_FAILURE" = signal ]]; then kill -TERM "$BASHPID"; fi
                return 42
            fi
            command rm "$@"
        }
        export -f rm
        if [[ "$failure" = status ]]; then
            [[ $(lane_remote launch) = probe-cleanup ]] || fail 'failed marker removal accepted'
        elif lane_remote launch; then
            fail 'interrupted probe succeeded'
        fi
    )
    [[ -z $(find "$tmp/project/lane" -mindepth 1 -print) ]] || fail 'failed or interrupted removal leaked marker'
done
printf existing > "$tmp/project/lane/.jailbox-write.preexisting"
[[ $(lane_remote launch) = ok ]] || fail 'launch with existing marker failed'
[[ $(cat "$tmp/project/lane/.jailbox-write.preexisting") = existing ]] || fail 'probe removed a pre-existing file'
sed 's/ rw / ro /' "$tmp/mountinfo" > "$tmp/changed"
mv "$tmp/changed" "$tmp/mountinfo"
[[ $(lane_remote full) = lane-mount ]] || fail 'read-only lane accepted'
# Exercise native mask observation with synthetic mount records and real
# empty-directory/null-device shapes. No write probe is permitted here.
# Device numbers belong to the Linux container, not the portable test host.
cp "$ROOT/tests/fixtures/validation-stat.sh" "$tmp/bin/stat"
chmod 755 "$tmp/bin/stat"
mkdir "$tmp/masked-directory"
chmod 755 "$tmp/masked-directory"
mask_remote() {
    PATH="$tmp/bin:$payload_path" bash "$tmp/remote" mounts "$tmp/project" '' false 0 4 2 \
        file "$mask_file" directory "$tmp/masked-directory" / "$tmp/project"
}
mask_mounts() {
    healthy
    {
        printf '2 0 0:1 / %s ro - tmpfs tmpfs ro\n' "$tmp/project"
        printf '3 0 0:2 /null %s rw - tmpfs tmpfs rw\n' "$mask_file"
        printf '4 0 0:3 / %s ro - tmpfs tmpfs ro\n' "$tmp/masked-directory"
    } >> "$tmp/mountinfo"
}
mask_file=/dev/null
mask_mounts
[[ $(mask_remote) = ok ]] || fail 'valid native mask representations rejected'
for mask_file in "$tmp/project/file" /dev/zero; do
    mask_mounts
    [[ $(mask_remote) = hidden-mask ]] || fail 'mask with wrong inode/device accepted'
done
mask_file=/dev/null
for defect in missing duplicate writable wrong-type shared child contents; do
    mask_mounts
    case "$defect" in
        missing) sed '$d' "$tmp/mountinfo" > "$tmp/changed"; mv "$tmp/changed" "$tmp/mountinfo" ;;
        duplicate) tail -1 "$tmp/mountinfo" >> "$tmp/changed"; cat "$tmp/changed" >> "$tmp/mountinfo" ;;
        writable|wrong-type|shared)
            case "$defect" in writable) rule='s/ ro / rw /' ;; wrong-type) rule='s/- tmpfs/- ext4/' ;; shared) rule='s/ - / shared:4 - /' ;; esac
            sed "\$ $rule" "$tmp/mountinfo" > "$tmp/changed"; mv "$tmp/changed" "$tmp/mountinfo" ;;
        child) printf '5 4 0:4 / %s/child rw - tmpfs tmpfs rw\n' "$tmp/masked-directory" >> "$tmp/mountinfo" ;;
        contents) printf exposed > "$tmp/masked-directory/exposed" ;;
    esac
    [[ $(mask_remote) = hidden-mask ]] || fail "ineffective mask accepted: $defect"
done
rm "$tmp/masked-directory/exposed"
mask_mounts
for producer in stat find; do
    partial=''
    [[ "$producer" != stat ]] || partial=1:3
    printf '#!/bin/bash\nprintf "%%s" %q\nexit 42\n' "$partial" > "$tmp/bin/$producer"
    chmod 755 "$tmp/bin/$producer"
    [[ $(mask_remote) = hidden-mask ]] || fail "failed mask $producer producer accepted"
    rm "$tmp/bin/$producer"
    if [[ "$producer" = stat ]]; then
        cp "$ROOT/tests/fixtures/validation-stat.sh" "$tmp/bin/stat"
        chmod 755 "$tmp/bin/stat"
    fi
    [[ $(mask_remote) = ok ]] || fail "healthy mask rejected after restoring $producer"
done
healthy
cat > "$tmp/bin/awk" <<'STUB'
#!/bin/bash
exit 42
STUB
chmod 755 "$tmp/bin/awk"
[[ $(PATH="$tmp/bin:$payload_path" remote) = mount:0 ]] || fail 'failed mount-table reader accepted'
printf 'PASS: session payload checks retain refusals, paths and producer failures\n'
