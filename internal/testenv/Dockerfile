# A real backend whose clock a test can shift. Only the wall clock is shifted;
# the steady clock is not, just as on a machine whose time is corrected.
ARG BASE
FROM ${BASE}
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends faketime \
 && rm -rf /var/lib/apt/lists/* \
 && echo '+0' > /clock
# Only the server itself gets the library. The shell that sets PostgreSQL up
# hangs with it. These names come before the real ones in PATH, and the server
# is the first process of its container.
RUN for server in redis-server postgres; do \
      real=$(command -v $server || ls /usr/lib/postgresql/*/bin/$server 2>/dev/null) || continue; \
      printf '#!/bin/sh\n[ $$ = 1 ] && export LD_PRELOAD=\047/usr/$LIB/faketime/libfaketime.so.1\047\nexec %s "$@"\n' "$real" > /usr/local/sbin/$server; \
      chmod 755 /usr/local/sbin/$server; \
    done
ENV FAKETIME_TIMESTAMP_FILE=/clock FAKETIME_NO_CACHE=1 FAKETIME_DONT_FAKE_MONOTONIC=1
