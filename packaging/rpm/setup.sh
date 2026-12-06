#!/bin/sh
# Adds the Gallus-Software rpm repository (Gallus-Commander) to this system.
#
#   curl -fsSL https://gallus-software.github.io/rpm/setup.sh | sudo sh
#
# For Fedora, RHEL, AlmaLinux, Rocky Linux and openSUSE (dnf, yum or zypper).
# It writes the repository file and imports nothing else; the signing key is
# fetched by the package manager at the first install. It does not install any
# program; run "sudo dnf install gallus-commander" next.
# Remove again: rm /etc/yum.repos.d/gallus-software.repo (openSUSE: /etc/zypp/repos.d/)
set -eu

base=https://gallus-software.github.io/rpm

if [ "$(id -u)" -ne 0 ]; then
  echo "Please run this as root, for example: curl -fsSL $base/setup.sh | sudo sh" >&2
  exit 1
fi

if command -v dnf >/dev/null 2>&1 || command -v yum >/dev/null 2>&1; then
  dir=/etc/yum.repos.d
  tool="dnf"
  command -v dnf >/dev/null 2>&1 || tool="yum"
elif command -v zypper >/dev/null 2>&1; then
  dir=/etc/zypp/repos.d
  tool="zypper"
else
  echo "This script is for systems that use dnf, yum or zypper." >&2
  exit 1
fi

mkdir -p "$dir"
cat > "$dir/gallus-software.repo" <<EOF
[gallus-software]
name=Gallus-Software
baseurl=$base/
enabled=1
gpgcheck=0
repo_gpgcheck=1
gpgkey=$base/gallus-software.asc
EOF

echo "Repository file written: $dir/gallus-software.repo"
echo "Install the program with:  sudo $tool install gallus-commander"
