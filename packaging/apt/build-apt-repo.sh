#!/bin/sh
# Builds the signed apt repository for Gallus-Commander from the .deb files of a
# GitHub release. Needs Linux with apt-utils (apt-ftparchive), gnupg and curl.
#
# Usage: build-apt-repo.sh VERSION OUTDIR KEYID
#   VERSION  release without the v, e.g. 0.8.5
#   OUTDIR   a checkout of the apt repository (existing pool/ files are kept)
#   KEYID    fingerprint of the signing key; GNUPGHOME selects the key ring
#
# Publish afterwards: git add -A && git commit && git push in OUTDIR.
set -eu

version=${1:?version}
out=${2:?output directory}
key=${3:?key id}
repo=Gallus-Software/gallus-commander
suite=stable

# The passphrase of the signing key is read from the terminal unless GPG_PASSPHRASE is set.
if [ -z "${GPG_PASSPHRASE:-}" ]; then
  printf 'Passphrase of the signing key: ' >&2
  stty -echo 2>/dev/null || true
  read -r GPG_PASSPHRASE
  stty echo 2>/dev/null || true
  echo >&2
fi
export GPG_PASSPHRASE

mkdir -p "$out/pool/main"
# release file name uses the GoReleaser architecture, the pool the Debian one
for pair in amd64:amd64 arm64:arm64 armv7:armhf; do
  src=${pair%%:*}
  deb=${pair##*:}
  name=gallus-commander_${version}_${deb}.deb
  [ -s "$out/pool/main/$name" ] ||     curl -fsSL -o "$out/pool/main/$name"       "https://github.com/$repo/releases/download/v$version/gallus-commander_${version}_linux_${src}.deb"
done

cd "$out"
# apt knows the 32-bit ARM architecture as armhf; the .deb says armhf inside
for arch in amd64 arm64 armhf; do
  mkdir -p "dists/$suite/main/binary-$arch"
  apt-ftparchive --arch "$arch" packages pool/main > "dists/$suite/main/binary-$arch/Packages"
  gzip -9nkf "dists/$suite/main/binary-$arch/Packages"
done

cat > apt-ftparchive.conf <<EOF
APT::FTPArchive::Release {
  Origin "Gallus-Software";
  Label "Gallus-Commander";
  Suite "$suite";
  Codename "$suite";
  Architectures "amd64 arm64 armhf";
  Components "main";
  Description "Gallus-Commander, a terminal file manager";
};
EOF
apt-ftparchive -c apt-ftparchive.conf release "dists/$suite" > "dists/$suite/Release"
rm -f apt-ftparchive.conf

gpg --batch --yes --pinentry-mode loopback --passphrase-fd 3 \
  --default-key "$key" --clearsign -o "dists/$suite/InRelease" "dists/$suite/Release" 3<<EOF
$GPG_PASSPHRASE
EOF
gpg --batch --yes --pinentry-mode loopback --passphrase-fd 3 \
  --default-key "$key" --detach-sign --armor -o "dists/$suite/Release.gpg" "dists/$suite/Release" 3<<EOF
$GPG_PASSPHRASE
EOF
gpg --export "$key" > gallus-software.gpg
gpg --export --armor "$key" > gallus-software.asc
echo "repository built in $out"
