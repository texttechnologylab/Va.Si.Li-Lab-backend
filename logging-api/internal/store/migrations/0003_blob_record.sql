-- Blob records (stage 5/6): same envelope and key as raw_record, plus the raw bytes (audio samples, avatar
-- stream packets). Separate table so queries on raw_record never read binary columns.
CREATE TABLE IF NOT EXISTS blob_record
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
    data           String CODEC(ZSTD(3)),
    body           String CODEC(ZSTD(1))
)
ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(fromUnixTimestamp64Micro(utc_us, 'UTC'))
ORDER BY (run_id, session_id, channel, seq)
SETTINGS non_replicated_deduplication_window = 100000;

-- One row per stored blob segment; blob segments have their own index sequence per run.
CREATE TABLE IF NOT EXISTS blob_segment
(
    run_id        UUID,
    segment_index UInt32,
    session_id    UUID,
    device_id     UUID,
    sha256        String,
    records       UInt32,
    bytes         UInt64,
    created_us    Int64,
    received_at   DateTime64(6, 'UTC')
)
ENGINE = ReplacingMergeTree
ORDER BY (run_id, segment_index);
