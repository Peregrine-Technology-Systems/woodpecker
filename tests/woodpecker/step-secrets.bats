#!/usr/bin/env bats
# #468: a step gets only the secrets it reads. Each variable that a workflow
# fills from a secret must be read ($NAME or ${NAME...}) by the workflow's own
# commands, by a script it runs, or by the shared helpers in lib/.

setup() {
  load 'bats-deps/bats-support/load'
  load 'bats-deps/bats-assert/load'
  cd "${BATS_TEST_DIRNAME}/../.."
}

# secret_vars FILE: the names of the variables FILE fills from a secret.
secret_vars() {
  awk '/^ *from_secret:/ { sub(/:.*/, "", prev); gsub(/ /, "", prev); print prev } { prev = $0 }' "$1"
}

# readers FILE: the workflow, the scripts it runs, and the shared helpers.
readers() {
  echo "$1"
  grep -v '^ *#' "$1" | grep -o 'scripts/woodpecker/[a-z-]*\.sh' | sort -u
  ls scripts/woodpecker/lib/*.sh
}

@test "the check sees the secrets it is meant to check" {
  run secret_vars .woodpecker/pts-build.yaml
  assert_output "WOODPECKER_API_TOKEN"
}

@test "every variable filled from a secret is read by the step" {
  local unread=""
  for workflow in .woodpecker/*.yaml; do
    for name in $(secret_vars "${workflow}"); do
      # shellcheck disable=SC2046
      grep -hv '^ *#' $(readers "${workflow}") | grep -qE "\\$\\{?${name}([^A-Z0-9_]|\$)" ||
        unread="${unread}${workflow}: ${name}"$'\n'
    done
  done
  assert_equal "${unread}" ""
}
