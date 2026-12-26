#!/bin/sh
# Packs the module as a proxy would serve it, installs it in an empty project
# in the folder $1, and puts two programs there for internal/node/sdks_test.go:
# run and app.
set -eu
from=$(cd "$(dirname "$0")/../.." && pwd)
module="github.com/Siddhesh-source/seki"
version=v0.0.1
at="$1/proxy/github.com/!siddhesh-source/seki/@v"
mkdir -p "$at" "$1/run.d" "$1/app.d"
cp "$from/go.mod" "$at/$version.mod"
echo "{\"Version\":\"$version\"}" > "$at/$version.info"
cd "$from"
python3 - "$at/$version.zip" "$module@$version" <<'PACK'
import os, sys, zipfile
with zipfile.ZipFile(sys.argv[1], "w") as z:
    for folder in ("api", "sdk/go"):
        for at, _, names in os.walk(folder):
            for name in names:
                z.write(os.path.join(at, name), f"{sys.argv[2]}/{at}/{name}")
    for name in ("go.mod", "LICENSE"):
        z.write(name, f"{sys.argv[2]}/{name}")
PACK
cp sdk/go/testdata/driver.go "$1/run.d/main.go"
cp examples/go/main.go "$1/app.d/main.go"
have=$(go env GOMODCACHE)
cd "$1"
# A cache of its own, so that this version is not taken for a real one later.
export GOMODCACHE="$1/cache" GOFLAGS="-modcacherw -mod=mod" GOWORK=off GOSUMDB=off GOPROXY="file://$1/proxy,file://$have/cache/download,https://proxy.golang.org"
go mod init example.com/empty 2> /dev/null
go get "$module@$version" 2> /dev/null
go build -o run ./run.d
go build -o app ./app.d
