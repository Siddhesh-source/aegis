#!/bin/sh
# Builds the package, installs it in an empty project in the folder $1, and
# puts two programs there for internal/node/sdks_test.go: run and app.
set -eu
from=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$1/source" "$1/src/main/java"
cp -r "$from/pom.xml" "$from/src" "$1/source"
cp "$from/driver/pom.xml" "$1"
cp "$from/driver/Driver.java" "$from/../../examples/java/App.java" "$1/src/main/java"
mvn -q -B -f "$1/source/pom.xml" package org.apache.maven.plugins:maven-deploy-plugin:3.1.4:deploy \
  "-DaltDeploymentRepository=built::file:$1/repository"
rm -r "$1/source"
mvn -q -B -U -f "$1/pom.xml" compile org.apache.maven.plugins:maven-dependency-plugin:3.11.0:build-classpath "-Dmdep.outputFile=$1/classpath"
printf '#!/bin/sh\nexec java -cp "%s/target/classes:%s" Driver\n' "$1" "$(cat "$1/classpath")" > "$1/run"
sed 's/Driver$/App/' "$1/run" > "$1/app"
chmod +x "$1/run" "$1/app"
