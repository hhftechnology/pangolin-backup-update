#!/usr/bin/env bash
set -euo pipefail
cd "${GITHUB_WORKSPACE:?}"
mkdir -p "$RUNNER_TEMP"/bundle/{images,dist}
trivy="$RUNNER_TEMP/trivy"
curl --fail --location --retry 3 --silent --show-error \
  https://github.com/aquasecurity/trivy/releases/download/v0.77.0/trivy_0.77.0_Linux-64bit.tar.gz \
  -o "$trivy.tar.gz"
echo "c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6  $trivy.tar.gz" | sha256sum -c -
tar -xzf "$trivy.tar.gz" -C "$RUNNER_TEMP" trivy
gate=(--severity "HIGH,CRITICAL" --exit-code 1 --no-progress)
"$trivy" fs "${gate[@]}" --scanners vuln,secret,misconfig \
  --skip-dirs .git --skip-dirs ui/node_modules --skip-dirs ui/dist .
for arch in amd64 arm64; do
  image="pabu-ci:$arch"
  docker buildx build --load --platform "linux/$arch" --provenance=false \
    --build-arg VERSION="$VERSION" --build-arg REVISION="$GITHUB_SHA" -t "$image" .
  test "$(docker image inspect -f '{{.Architecture}} {{.Config.User}}' "$image")" = "$arch 65532:65532"
  archive="$RUNNER_TEMP/bundle/images/$arch.tar"
  docker save -o "$archive" "$image"
  # Measure unpacked content independently of the runner's Docker storage driver.
  container=$(docker create --platform "linux/$arch" "$image")
  bytes=$(docker export "$container" | wc -c)
  docker rm "$container"
  echo "$image exported root filesystem $bytes bytes"
  test "$bytes" -lt $((25 * 1024 * 1024))
  "$trivy" image --input "$archive" --platform "linux/$arch" "${gate[@]}" --scanners vuln,secret
  "$trivy" image --input "$archive" --platform "linux/$arch" --format cyclonedx \
    --output "$RUNNER_TEMP/bundle/dist/sbom-linux-$arch.cdx.json"
done
