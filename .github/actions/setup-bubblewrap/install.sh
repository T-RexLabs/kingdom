#!/usr/bin/env bash
# Builds the oldest Bubblewrap release Kingdom supports into /usr/local/bin,
# one of the system paths Kingdom looks in, and lets that binary create user
# namespaces under Ubuntu's AppArmor restriction.
set -euo pipefail

version="0.12.0"
sha256="9760d007363e3abba7c747489910f9f82d9fca53ba3bd3282e396fa3c97a3314"
archive="bubblewrap-${version}.tar.xz"

sudo apt-get update -qq
sudo apt-get install -y -qq --no-install-recommends libcap-dev meson ninja-build pkg-config

curl -fsSL --retry 3 -o "$RUNNER_TEMP/$archive" \
  "https://github.com/containers/bubblewrap/releases/download/v${version}/${archive}"
printf '%s  %s\n' "$sha256" "$RUNNER_TEMP/$archive" | sha256sum --check -
tar -xJf "$RUNNER_TEMP/$archive" -C "$RUNNER_TEMP"

source_dir="$RUNNER_TEMP/bubblewrap-${version}"
meson setup "$source_dir/build" "$source_dir" --prefix=/usr/local \
  -Dman=disabled -Dtests=false -Dselinux=disabled \
  -Dbash_completion=disabled -Dzsh_completion=disabled
meson compile -C "$source_dir/build"
sudo meson install -C "$source_dir/build"

# Ubuntu lets only binaries with an AppArmor profile that grants userns create
# unprivileged user namespaces.
if [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)" = 1 ]; then
  sudo tee /etc/apparmor.d/kingdom-ci-bwrap >/dev/null <<'PROFILE'
abi <abi/4.0>,
include <tunables/global>

profile kingdom-ci-bwrap /usr/local/bin/bwrap flags=(unconfined) {
  userns,
}
PROFILE
  sudo apparmor_parser -r /etc/apparmor.d/kingdom-ci-bwrap
fi

/usr/local/bin/bwrap --version
/usr/local/bin/bwrap --unshare-user --unshare-pid --unshare-net --ro-bind / / -- /bin/true
