# Sourced, not run: getting an Omniglass release to run a lab on (upgrade.sh,
# and walkthroughs.sh check --release, #4345). UPGRADE_RELEASES names another
# place to download releases from.
#
#   release_download <version> <dir>   download <version> (0.3.0) for this machine, check it
#                                      against its checksums, and leave <dir>/omniglass
#   release_build <tag> <dir>          build tag <tag> (v0.3.0) from source into
#                                      <dir>/src/bin/omniglass and its image, for a
#                                      machine that cannot pull the release image
#   release_env                        drop what this shell exports that would change
#                                      what a lab on a release runs

release_download() {
  local version=$1 dir=$2 os arch tar base
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64 | arm64) arch=arm64 ;; *) echo "no release for $(uname -m)" >&2; return 1 ;; esac
  mkdir -p "$dir"
  tar=omniglass_${version}_${os}_${arch}.tar.gz
  base=${UPGRADE_RELEASES:-https://github.com/hyperscaleav/omniglass/releases/download}/v$version
  curl -fsSL -o "$dir/checksums.txt" "$base/checksums.txt" || { echo "no release $version at $base" >&2; return 1; }
  curl -fsSL -o "$dir/$tar" "$base/$tar" || { echo "release $version has no $tar" >&2; return 1; }
  (cd "$dir" && grep "  $tar\$" checksums.txt | sha256sum -c - >/dev/null) || { echo "$tar does not match its checksum" >&2; return 1; }
  tar -xzf "$dir/$tar" -C "$dir" omniglass
}

release_build() {
  local tag=$1 dir=$2 origin
  if [ ! -d "$dir/src/.git" ]; then
    origin=$(git remote get-url origin) || return 1
    mkdir -p "$dir"
    git clone -q --depth 1 --branch "$tag" "$origin" "$dir/src" || { echo "no tag $tag at $origin" >&2; return 1; }
  fi
  # An older Makefile ignores SHARED_TAG=0 and would hand the release the
  # shared omniglass:dev tag that other checkouts on this machine run.
  grep -q '^SHARED_TAG ' "$dir/src/Makefile" || { echo "$tag cannot be built without taking over the shared omniglass:dev image tag; leave BUILD=1 out" >&2; return 1; }
  # A build of its own: what this shell passed to make is not for that tree.
  env -u MAKEFLAGS -u MFLAGS -u MAKELEVEL -u DIR -u RELEASE -u BUILD -u ID make -C "$dir/src" SHARED_TAG=0 >&2
}

release_env() {
  unset OMNIGLASS_LAB_IMAGE
}
