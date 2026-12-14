ARG BASE_IMAGE=scratch
FROM ${BASE_IMAGE}
COPY voxkite /usr/local/bin/voxkite
COPY voxkite-worker /usr/local/bin/voxkite-worker
COPY catalog.json /opt/voxkite/catalog.json
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/voxkite", "serve", "--runtime", "worker", "--host", "0.0.0.0", "--worker-path", "/usr/local/bin/voxkite-worker", "--catalog", "/opt/voxkite/catalog.json", "--model-cache", "/state/models", "--token-file", "/state/credentials.json", "--tls-cert", "/tls/cert.pem", "--tls-key", "/tls/key.pem"]
