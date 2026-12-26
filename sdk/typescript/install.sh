#!/bin/sh
# Builds the package, installs it in an empty project in the folder $1, and
# puts two programs there for internal/node/sdks_test.go: run and app.
set -eu
from=$(cd "$(dirname "$0")" && pwd)
mkdir "$1/source"
cp -r "$from/src" "$from"/*.json "$from/README.md" "$1/source"
(cd "$1/source" && npm ci --silent --no-audit --no-fund && npm pack --silent --pack-destination "$1" > /dev/null)
rm -r "$1/source"
cd "$1"
npm init -y > /dev/null
npm install --silent --no-audit --no-fund ./*.tgz
cp "$from/driver.mjs" "$from/../../examples/typescript/app.mjs" .
printf '#!/bin/sh\nexec node "%s/driver.mjs"\n' "$1" > run
printf '#!/bin/sh\nexec node "%s/app.mjs"\n' "$1" > app
chmod +x run app
