FROM agentmemory/memory-core@sha256:8d8c72cc6eb9dd78665af65c7ca5cba8f266e54e620930e2826e078b1dd6c855
LABEL dev.mlink.component="memory-core" dev.mlink.overlay="1"
COPY src/ /app/src/
COPY extraction-failover.mjs /app/extraction-failover.mjs
COPY LICENSE /app/LICENSE.memorycore
CMD ["node","--import","/app/extraction-failover.mjs","--import","tsx","src/gateway/server.ts"]
