#!/usr/bin/env bash
# Smoke-test a Reconify container image the way the README documents it:
# networking disabled, read-only root filesystem, a writable /work mount.
#
#   scripts/container-smoke.sh IMAGE [EXPECTED_VERSION]
#
# Checks that the image runs as a non-root user, that `--version` reports
# EXPECTED_VERSION when given, and that a real reconcile over a repository
# fixture succeeds and writes its result into /work. Running with
# `--network none` keeps the "no network access at runtime" guarantee honest.
set -euo pipefail

image="${1:?usage: scripts/container-smoke.sh IMAGE [EXPECTED_VERSION]}"
expected_version="${2:-}"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixture="$root/evals/001-missing-payment"

fail() {
	echo "container smoke: FAIL: $*" >&2
	exit 1
}

run_sandboxed() {
	docker run --rm --network none --read-only \
		--cap-drop ALL --security-opt no-new-privileges "$@"
}

# 1. The image declares a non-root user.
user="$(docker image inspect --format '{{.Config.User}}' "$image")"
case "$user" in
"" | 0 | 0:* | root | root:*) fail "image user is '${user:-<unset>}', want a non-root user" ;;
esac
echo "image user: $user"

# 2. --version reports the build version.
version_output="$(run_sandboxed "$image" --version)"
echo "$version_output"
if [[ -n "$expected_version" && "$version_output" != "reconify version $expected_version "* ]]; then
	fail "--version printed '$version_output', want version $expected_version"
fi

# 3. A real reconcile with no network and a read-only root filesystem.
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cp -R "$fixture/inputs" "$work/inputs"
cp "$fixture/reference/reconify.yaml" "$work/reconify.yaml"
# The container user does not own the host directory.
chmod -R a+rwX "$work"

run_sandboxed -v "$work:/work" "$image" reconcile --agent --out result.json ||
	fail "reconcile exited with status $?"

[[ -s "$work/result.json" ]] || fail "reconcile did not write /work/result.json"

# On Linux, bind-mounted files keep the writer's uid; prove it was not root.
# The file is mode 0600 and owned by the container user, so the host user
# may not be able to read it; the content check below uses stdout instead.
if [[ "$(uname -s)" == "Linux" ]]; then
	owner="$(stat -c %u "$work/result.json")"
	[[ "$owner" != "0" ]] || fail "result.json was written by uid 0"
	echo "result.json owner uid: $owner"
fi

result="$(run_sandboxed -v "$work:/work" "$image" reconcile --agent)" ||
	fail "reconcile to stdout exited with status $?"
grep -q '"type":"unmatched_left"' <<<"$result" ||
	fail "reconcile output is missing the expected unmatched_left event"

echo "container smoke: OK ($image)"
