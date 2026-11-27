-- Raw layer: every record exactly as the client sent it (Documentation/LoggingProtocol.md, section 3).
-- Append-only; typed tables are derived from it and can be rebuilt.
--
-- Key = the protocol's idempotency key (run, session, channel, seq). ReplacingMergeTree removes duplicates that
-- slip past insert deduplication; queries that must be exact use FINAL.
-- Partitioned by the record's own (device) time, so a re-upload lands in the same partition as the original.
CREATE TABLE IF NOT EXISTS raw_record
(
    run_id         UUID,
    session_id     UUID,
    device_id      UUID,
    segment_index  UInt32,
    channel        LowCardinality(String),
    seq            UInt64,
    schema_version UInt16,
    mono_us        Int64 CODEC(Delta, ZSTD),
    utc_us         Int64 CODEC(Delta, ZSTD),
    frame          Int32 CODEC(Delta, ZSTD),
    received_at    DateTime64(6, 'UTC'),
    data           String CODEC(ZSTD(3))
)
ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(fromUnixTimestamp64Micro(utc_us, 'UTC'))
ORDER BY (run_id, session_id, channel, seq)
SETTINGS non_replicated_deduplication_window = 100000;

-- One row per stored segment: lets the API tell a retry (same content) from a conflict (different content).
CREATE TABLE IF NOT EXISTS segment
(
    run_id        UUID,
    segment_index UInt32,
    session_id    UUID,
    device_id     UUID,
    sha256        String,
    records       UInt32,
    created_us    Int64,
    received_at   DateTime64(6, 'UTC')
)
ENGINE = ReplacingMergeTree
ORDER BY (run_id, segment_index);
