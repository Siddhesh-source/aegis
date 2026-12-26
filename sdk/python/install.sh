#!/bin/sh
# Builds the package, installs it in an empty project in the folder $1, and
# puts two programs there for internal/node/sdks_test.go: run and app.
set -eu
from=$(cd "$(dirname "$0")" && pwd)
cp -r "$from" "$1/source" # building leaves files behind
python3 -m venv "$1/env"
"$1/env/bin/pip" -q --disable-pip-version-check wheel --no-deps -w "$1/dist" "$1/source"
"$1/env/bin/pip" -q --disable-pip-version-check install "$1"/dist/*.whl
cp "$from/driver.py" "$from/../../examples/python/app.py" "$1"
rm -r "$1/source"
printf '#!/bin/sh\nexec "%s/env/bin/python" "%s/driver.py"\n' "$1" "$1" > "$1/run"
printf '#!/bin/sh\nexec "%s/env/bin/python" "%s/app.py"\n' "$1" "$1" > "$1/app"
chmod +x "$1/run" "$1/app"
