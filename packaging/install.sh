#!/bin/sh
# Installs Gallus-Commander from an unpacked release archive.
#   sudo ./install.sh            installs into /usr/local
#   ./install.sh "$HOME/.local"  installs for the current user only
set -eu

prefix="${1:-/usr/local}"
here="$(cd "$(dirname "$0")" && pwd)"

if [ ! -f "$here/gcom" ]; then
    echo "gcom not found next to this script." >&2
    exit 1
fi

mkdir -p "$prefix/bin" "$prefix/share/man/man1"
install -m 0755 "$here/gcom" "$prefix/bin/gcom"
ln -sf gcom "$prefix/bin/gallus-commander"
if [ -f "$here/gcom.1.gz" ]; then
    install -m 0644 "$here/gcom.1.gz" "$prefix/share/man/man1/gcom.1.gz"
    ln -sf gcom.1.gz "$prefix/share/man/man1/gallus-commander.1.gz"
fi
echo "Installed gcom and gallus-commander in $prefix/bin"
