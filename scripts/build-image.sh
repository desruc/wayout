#!/bin/sh
set -eu

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <version> <image-reference>" >&2
  exit 2
fi

version=$1
image_reference=$2

docker build --platform linux/amd64 --build-arg VERSION="$version" --tag "$image_reference" .

reported_version=$(docker run --rm --platform linux/amd64 \
  --read-only --cap-drop=ALL --net=host --pid=host \
  "$image_reference" --version)

if [ "$reported_version" != "wayout $version" ]; then
  echo "$image_reference reports \"$reported_version\", want \"wayout $version\"" >&2
  exit 1
fi

echo "$image_reference reports \"$reported_version\""
