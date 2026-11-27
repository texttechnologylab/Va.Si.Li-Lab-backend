# logging-api

Receives Va.Si.Li-Lab study data (segment files uploaded by the VR client) and stores it in ClickHouse.

```bash
docker compose up -d --build                 # ClickHouse + logging-api on :8020, API key "dev-key"
curl http://127.0.0.1:8020/v1/health
```

Configuration, endpoints, storage layout and tests: [docs/logging_api.md](../docs/logging_api.md).
Wire format: `Documentation/LoggingProtocol.md` in the Va.Si.Li-Lab repository.

| Path | |
|---|---|
| `cmd/logging-api/` | Entry point, configuration from environment variables |
| `internal/api/` | HTTP handlers |
| `internal/protocol/` | Segment and blob segment parsing and validation, channel catalogue (`channels.go`, `blob.go`) |
| `internal/audio/` | Builds a session's gap-padded WAV from its audio chunks |
| `internal/store/` | ClickHouse store and migrations |
| `internal/clickhouse/` | Minimal client for ClickHouse's HTTP interface |
