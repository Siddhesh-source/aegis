#!/bin/sh
# Builds the package, installs it in an empty project in the folder $1, and
# puts a program called run there for internal/node/sdks_test.go.
set -eu
from=$(cd "$(dirname "$0")" && pwd)
cp -r "$from" "$1/source" # building leaves files behind
python3 -m venv "$1/env"
"$1/env/bin/pip" -q --disable-pip-version-check wheel --no-deps -w "$1/dist" "$1/source"
"$1/env/bin/pip" -q --disable-pip-version-check install "$1"/dist/*.whl
cp "$from/driver.py" "$1/driver.py"
rm -r "$1/source"
printf '#!/bin/sh\nexec "%s/env/bin/python" "%s/driver.py"\n' "$1" "$1" > "$1/run"
chmod +x "$1/run"
