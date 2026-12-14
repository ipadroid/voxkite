# In-memory embedding retrieval

This example requires an existing, explicitly configured Voxkite service with `/v1/embedding/encode` enabled and a model supporting both `retrieval-document-v1` and `retrieval-query-v1` in the same vector space. It does not configure or start the service. The example has been verified on macOS with [Embedded Serve and Qwen Q8](../../evidence/E08-01.md).

With that service running locally, set `VOXKITE_TOKEN` to its inference token and run from the repository root:

```sh
CGO_ENABLED=0 go -C voxkite run ./examples/embedding \
  -endpoint http://127.0.0.1:18080 -model qwen3-embedding-0.6b-q8_0 \
  -query 'check the weather forecast'
```

Omit `VOXKITE_TOKEN` for a service that accepts unauthenticated requests. The existing client permits HTTPS endpoints and loopback HTTP endpoints. The example applies a 30-second total deadline and can be interrupted with Ctrl-C. It sends 20 synthetic descriptions in batches of 8, 8 and 4, then sends the query separately. It ranks with cosine similarity in memory, prints at most three tool IDs and descriptions, and neither executes tools nor stores an index. If the vector space changes, rebuild any index from the descriptions; this example rebuilds its in-memory vectors on each run.

For an existing authenticated endpoint, the equivalent single-query request can be inspected with curl:

```sh
curl --fail-with-body https://your-service.example/v1/embedding/encode \
  -H "Authorization: Bearer $VOXKITE_TOKEN" -H 'Content-Type: application/json' \
  -d '{"model":"your-model","input":["find a book"],"profile":"retrieval-query-v1"}'
```

Omit the authorization header for an unauthenticated service. Curl displays the response vectors; the Go example does not.
