#!/bin/sh
# Builds the signed rpm repository for Gallus-Commander from the .rpm files of a
# GitHub release. Needs Linux with createrepo_c, gnupg and curl.
#
# Usage: build-rpm-repo.sh VERSION OUTDIR KEYID
#   VERSION  release without the v, e.g. 0.8.5
#   OUTDIR   a checkout of the rpm repository (older packages are kept)
#   KEYID    fingerprint of the signing key; GNUPGHOME selects the key ring
#
# The key's passphrase is read from the terminal unless GPG_PASSPHRASE is set.
# Only the repository metadata (repodata/repomd.xml) is signed; it holds the
# checksum of every package, so dnf checks them with repo_gpgcheck=1.
set -eu

version=${1:?version}
out=${2:?output directory}
key=${3:?key id}
repo=Gallus-Software/gallus-commander

if [ -z "${GPG_PASSPHRASE:-}" ]; then
  printf 'Passphrase of the signing key: ' >&2
  stty -echo 2>/dev/null || true
  read -r GPG_PASSPHRASE
  stty echo 2>/dev/null || true
  echo >&2
fi
export GPG_PASSPHRASE

mkdir -p "$out/packages"
for arch in amd64 arm64 armv7; do
  name=gallus-commander_${version}_linux_${arch}.rpm
  [ -s "$out/packages/$name" ] || \
    curl -fsSL -o "$out/packages/$name" "https://github.com/$repo/releases/download/v$version/$name"
done

cd "$out"
createrepo_c --general-compress-type gz --update . >/dev/null
printf '%s' "$GPG_PASSPHRASE" | gpg --batch --yes --pinentry-mode loopback --passphrase-fd 0 \
  --default-key "$key" --detach-sign --armor -o repodata/repomd.xml.asc repodata/repomd.xml
gpg --export --armor "$key" > gallus-software.asc
echo "repository built in $out"
