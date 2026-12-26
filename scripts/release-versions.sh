#!/usr/bin/env bash
set -euo pipefail
current=$1
increment=$2
[[ $current =~ ^4\.[0-9]+\.[0-9]+$ ]] || exit 1

next_version() {
  local major minor patch
  IFS=. read -r major minor patch <<< "$1"
  case "$2" in
    major) echo "$((major + 1)).0.0" ;;
    minor) echo "$major.$((minor + 1)).0" ;;
    patch) echo "$major.$minor.$((patch + 1))" ;;
    *) exit 1 ;;
  esac
}

# A new major may already be staged in the package and lockfile. Publish it
# once, then resume the usual commit-message based increments.
# On a workflow retry the new tag can already exist on the bot commit
# *after* the triggering revision. Only count tags reachable from this HEAD.
if [[ $current == *.0.0 && -z $(git tag --merged HEAD --list "v$current") ]]; then
  app=$current
else
  [[ $increment != major ]] || { echo "Update Go module paths before the next major release" >&2; exit 1; }
  app=$(next_version "$current" "$increment")
fi
echo "new_version=$app"
echo "go_version=$app"
