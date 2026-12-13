#!/usr/bin/env bash
# Downloads an OpenCode release archive, checks its SHA-256 and installs the
# executable at DEST. Nothing is left at DEST unless the checksum matches.
#
# Usage: fetch_opencode.sh URL SHA256 DEST
set -euo pipefail

url=$1
want=$2
dest=$3

mkdir -p "$(dirname "$dest")"
# The download stays next to DEST, so the final move cannot leave half a file.
work=$(mktemp -d "$(dirname "$dest")/.fetch.XXXXXX")
trap 'rm -rf "$work"' EXIT

curl -fsSL --proto '=https' --proto-redir '=https' --connect-timeout 20 --max-time 900 --retry 3 --retry-connrefused -o "$work/archive" "$url"
if command -v sha256sum >/dev/null; then
	got=$(sha256sum "$work/archive")
else
	got=$(shasum -a 256 "$work/archive")
fi
got=${got%% *}
if [[ $got != "$want" ]]; then
	echo "fetch_opencode: $url has SHA-256 $got, expected $want" >&2
	exit 1
fi

# Each release archive holds the executable alone, at its top level.
mkdir "$work/unpacked"
case $url in
*.zip) unzip -q "$work/archive" opencode -d "$work/unpacked" ;;
*) tar -xzf "$work/archive" -C "$work/unpacked" opencode ;;
esac
chmod 755 "$work/unpacked/opencode"
mv "$work/unpacked/opencode" "$dest"
