FROM mirror.gcr.io/library/node:22-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates procps gawk ncurses-bin && rm -rf /var/lib/apt/lists/*
# A real pi too, when run.sh is asked for one (REAL_PI=<version>).
ARG REAL_PI=
RUN if [ -n "$REAL_PI" ]; then npm install -g "@earendil-works/pi-coding-agent@$REAL_PI" && npm cache clean --force; fi
# The relay (which serves the viewer it was built with) and the sessions' agent.
COPY relay /usr/local/bin/reminal-relay
COPY agent /usr/local/bin/reminal
COPY fake-cli.sh shell.sh real-pi.sh long-model.mjs fake-provider.ts /
ENV REMINAL_RELAY=ws://127.0.0.1:18080/ws REMINAL_WEB=http://127.0.0.1:18080
CMD ["sleep", "infinity"]
