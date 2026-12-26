# Protect an endpoint in 15 minutes

You need Docker, Git, Go 1.27 or later, and your own language: Go, Python 3.10, Node.js 20, or Java 17 with Maven. At the end, a user can log in three times an hour, and the fourth try gets a `429`.

## 1. Start Seki

```sh
git clone https://github.com/Siddhesh-source/seki && cd seki
docker run -d --name seki-redis -p 127.0.0.1:6379:6379 redis:8.12.2 redis-server --maxmemory-policy noeviction
go run ./cmd/seki -config examples/dev/seki.json
```

It says `ready`. Leave it running, and open a second terminal in the same folder.

The limits are in [`examples/dev/shop.json`](../examples/dev/shop.json). A policy matches a request by its **descriptors**: names and values such as `user` and `endpoint`. The policy `login` counts for each user.

## 2. Start an application

Each one is a single file of about 40 lines with the endpoint `/login`.

**Go:** [`examples/go/main.go`](../examples/go/main.go)

```sh
go run ./examples/go
```

**Python:** [`examples/python/app.py`](../examples/python/app.py)

```sh
python3 -m venv /tmp/guide && /tmp/guide/bin/pip install ./sdk/python
/tmp/guide/bin/python examples/python/app.py
```

**TypeScript or JavaScript:** [`examples/typescript/app.mjs`](../examples/typescript/app.mjs)

```sh
(cd sdk/typescript && npm ci && npm pack --pack-destination /tmp)
mkdir -p /tmp/guide && cp examples/typescript/app.mjs /tmp/guide && cd /tmp/guide
npm init -y && npm install /tmp/siddhesh-source-seki-0.1.0.tgz && node app.mjs
```

**Java:** [`examples/java/App.java`](../examples/java/App.java)

```sh
mvn -q -f sdk/java/pom.xml package dependency:copy-dependencies
java -cp "sdk/java/target/seki-client-0.1.0-SNAPSHOT.jar:sdk/java/target/dependency/*" examples/java/App.java
```

## 3. Use up the limit

```sh
for i in 1 2 3 4; do curl -i "localhost:9000/login?user=alice"; done
```

The fourth answer is `429 Too Many Requests`, and `Retry-After` says when to come back. With `user=bob` you can go on.

## 4. Take Seki away

Stop Seki with Ctrl-C, and log in as `carol`. The application still answers: its **fallback** decides. In the examples that is a limit of 3 an hour in the application itself. The other choices are open and closed. There is no default, because it depends on what the endpoint is worth.

## 5. Put it into your own service

1. Install the package: [Go](../sdk/go/README.md), [Python](../sdk/python/README.md), [TypeScript](../sdk/typescript/README.md), [Java](../sdk/java/README.md).
2. Make one client when the program starts.
3. Ask before the work begins. If the answer is no, send `429`, `Retry-After` and `Cache-Control: no-store`.
4. Write a policy for it. [Which algorithm?](ALGORITHMS.md) [What does a policy say?](API.md#4-policies)

The example has no encryption, and a token that everybody knows. [Operations](OPERATIONS.md#7-configuration) describes a real node.

To clean up: `docker rm -f seki-redis`.
