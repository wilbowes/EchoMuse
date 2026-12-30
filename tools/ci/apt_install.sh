#!/usr/bin/env bash
# Install Ubuntu packages on a CI runner: tools/ci/apt_install.sh <package>...
#
# `apt-get update` may fail. The runner image also lists Microsoft's package
# repository, and when that answered 403 (2026-12-21) update exited non-zero
# although Ubuntu's own lists, where our packages come from, were fine. The
# install is what has to work, so that alone decides the result.
#
# Call it as a command of its own. On the left of && or || a failure would
# not stop the step: the scenario job lost its ffmpeg that way and went red
# in a timer test instead.
set -uo pipefail

if [ $# -eq 0 ]; then
  echo "usage: $0 <package>..." >&2
  exit 2
fi

if ! sudo apt-get update -q; then
  echo "::warning::apt-get update failed; installing $* from the lists it could get"
fi

if ! sudo apt-get install -y -q --no-install-recommends "$@"; then
  echo "::error::could not install $*; the step that needs it was not run"
  exit 1
fi
