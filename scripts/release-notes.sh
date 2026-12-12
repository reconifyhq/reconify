#!/usr/bin/env bash
# Print the GitHub release body for VERSION (no leading "v"): the matching
# CHANGELOG.md section, then download and container image instructions.
#
#   scripts/release-notes.sh 0.8.0 > release-notes.md
#
# A stable version must have a "## [VERSION]" section in CHANGELOG.md; the
# script exits 1 otherwise so a release cannot ship without notes. Prereleases
# (versions containing "-") fall back to a pointer at the Unreleased section.
set -euo pipefail

version="${1:?usage: scripts/release-notes.sh VERSION}"
version="${version#v}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image="ghcr.io/reconifyhq/reconify"

# Lines after "## [VERSION]" (with or without a date) up to the next "## [".
# index() matches the heading literally, so dots in VERSION are not regex.
changes="$(awk -v heading="## [${version}]" '
	index($0, heading) == 1 { found = 1; next }
	found && /^## \[/ { exit }
	found { print }
' "$root/CHANGELOG.md" | sed '/./,$!d')"

if [[ -z "$changes" ]]; then
	if [[ "$version" != *-* ]]; then
		echo "CHANGELOG.md has no '## [${version}]' section; move the Unreleased notes under it before tagging." >&2
		exit 1
	fi
	changes="Prerelease build. See the Unreleased section of [CHANGELOG.md](https://github.com/reconifyhq/reconify/blob/main/CHANGELOG.md)."
fi

cat <<EOF
## Reconify ${version}

${changes}

## Downloads

- **Linux (amd64)**: \`reconify-linux-amd64\`
- **Linux (arm64)**: \`reconify-linux-arm64\`
- **macOS (Intel)**: \`reconify-darwin-amd64\`
- **macOS (Apple Silicon)**: \`reconify-darwin-arm64\`
- **Windows (amd64)**: \`reconify-windows-amd64.exe\`

## Container image

\`${image}:${version}\` for \`linux/amd64\` and \`linux/arm64\`. It runs as a non-root user and needs no network access:

\`\`\`bash
docker run --rm --network none --read-only -v "\$PWD:/work" ${image}:${version} reconcile --agent --out result.json
\`\`\`

## Checksums

See \`checksums.txt\` for SHA256 checksums of all binaries.
EOF
