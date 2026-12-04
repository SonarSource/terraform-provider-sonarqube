#!/usr/bin/env bash
# Run shellcheck on each shell script of the repository. The import.sh files
# of examples/ go into docs/ without a shebang, thus they are checked as bash.
# Each other script is checked as the shell of its shebang.
set -uo pipefail

status=0
git ls-files -z -- '*.sh' ':!examples/*/import.sh' | xargs -0 -r shellcheck || status=1
git ls-files -z -- 'examples/*/import.sh' | xargs -0 -r shellcheck --shell=bash || status=1
exit "${status}"
