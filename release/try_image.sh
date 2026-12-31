#!/usr/bin/env bash
# Use an image of knoten as compose.yaml does, and stop at the first thing that is wrong. Only this computer reaches the server,
# and the two volumes are new and removed at the end.
#
#   release/try_image.sh IMAGE VERSION
set -euo pipefail

image=$1
version=$2
name="knoten-try-$$"
options=(--read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges:true
  --volume "$name-data:/data" --volume "$name-key:/key")

clean_up() {
  docker rm --force "$name" >/dev/null 2>&1 || true
  docker volume rm "$name-data" "$name-key" >/dev/null 2>&1 || true
}
trap clean_up EXIT

fail() {
  echo "Error: $1" >&2
  docker logs "$name" >&2 || true
  exit 1
}

knoten() {
  echo "knoten $*" >&2
  docker run --rm "${options[@]}" "$image" "$@"
}

built=$(knoten version)
[[ $built == "knoten $version,"* ]] || fail "the image does not have the version $version, but: $built"
licenses=$(knoten licenses)
[[ $licenses == *"License expression: "* ]] || fail "the licenses are missing"
knoten init
knoten create Tree --body "It needs [[Water]]. #garden"
found=$(knoten search gard)
[[ $found == *Tree* ]] || fail "the search does not find the note: $found"

echo "knoten serve" >&2
docker run --detach --name "$name" --publish 127.0.0.1::7979 "${options[@]}" "$image" \
  serve --listen 0.0.0.0:7979 --public-url https://notes.example.org >/dev/null
health=starting
for ((second = 0; second < 90; second++)); do
  health=$(docker inspect --format '{{.State.Health.Status}}' "$name")
  [[ $health == starting ]] || break
  sleep 1
done
[[ $health == healthy ]] || fail "the server is $health"
page=$(curl --silent --show-error --fail --header "Host: notes.example.org" "http://$(docker port "$name" 7979/tcp)/") ||
  fail "the server does not give its start page"
[[ $page == *"<script"* ]] || fail "the server has no web pages"
docker exec "$name" knoten check
docker exec "$name" knoten backup /data/copy.db
docker exec "$name" knoten check --database /data/copy.db
docker stop "$name" >/dev/null
code=$(docker inspect --format '{{.State.ExitCode}}' "$name")
[[ $code == 0 ]] || fail "the server ended with $code"
echo "OK: $image works"
