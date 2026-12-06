#!/bin/sh
# Adds the Gallus-Software apt repository (Gallus-Commander) to this system.
#
#   curl -fsSL https://gallus-software.github.io/apt/setup.sh | sudo sh
#
# It installs the signing key and the package source, then runs "apt-get update".
# It does not install any program; run "sudo apt install gallus-commander" next.
# Remove again: rm /etc/apt/sources.list.d/gallus-software.list /etc/apt/keyrings/gallus-software.asc
set -eu

base=https://gallus-software.github.io/apt
keyfile=/etc/apt/keyrings/gallus-software.asc
listfile=/etc/apt/sources.list.d/gallus-software.list

if [ "$(id -u)" -ne 0 ]; then
  echo "Please run this as root, for example: curl -fsSL $base/setup.sh | sudo sh" >&2
  exit 1
fi
if ! command -v apt-get >/dev/null 2>&1; then
  echo "This script is for Debian, Ubuntu and similar systems that use apt." >&2
  exit 1
fi

install -d -m 0755 /etc/apt/keyrings
if command -v curl >/dev/null 2>&1; then
  curl -fsSL "$base/gallus-software.asc" -o "$keyfile.new"
elif command -v wget >/dev/null 2>&1; then
  wget -q -O "$keyfile.new" "$base/gallus-software.asc"
else
  echo "Neither curl nor wget is installed. Install one with: apt install curl" >&2
  exit 1
fi
if ! grep -q "BEGIN PGP PUBLIC KEY BLOCK" "$keyfile.new"; then
  rm -f "$keyfile.new"
  echo "The downloaded file is not a public key; nothing was changed." >&2
  exit 1
fi
mv "$keyfile.new" "$keyfile"
chmod 0644 "$keyfile"

echo "deb [signed-by=$keyfile] $base stable main" > "$listfile"
apt-get update

echo
echo "Done. Install the program with:  sudo apt install gallus-commander"
